package uart

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/meanshe/uart-mcp/internal/contracts"
	"github.com/meanshe/uart-mcp/internal/logx"
	"github.com/meanshe/uart-mcp/internal/mcperrors"
)

// 会话状态。
const (
	StateOpening = "opening"
	StateReady   = "ready"
	StateBusy    = "busy"
	StateDead    = "dead"
	StateClosing = "closing"
	StateClosed  = "closed"
)

// Session 是一个打开的串口会话。
type Session struct {
	ID      string
	Port    string
	Target  string
	Source  string
	Backend Backend
	Log     *Log
	Cap     *Capture

	mu      sync.Mutex
	opMu    sync.Mutex // 串行化 send+wait 与 AT 执行，避免响应串扰
	state   string
	errText string
	bytesTX int64
	created float64
	lastUse float64
	closed  bool
	stop    chan struct{}
	wg      sync.WaitGroup
}

// NewSession 构造一个会话。抽成导出函数是为了让 AT 引擎等上层能在
// 测试里注入 mock Backend，从而无需真实串口即可跑通全流程自检。
func NewSession(id, port, target, source string, backend Backend, log *Log, cap *Capture) *Session {
	now := float64(time.Now().UnixNano()) / 1e9
	if log == nil {
		log = NewLog(0)
	}
	return &Session{
		ID: id, Port: port, Target: target, Source: source,
		Backend: backend, Log: log, Cap: cap,
		state: StateReady, created: now, lastUse: now, stop: make(chan struct{}),
	}
}

// Start 启动后台读线程；测试里注入 mock 后端时可不调用，直接往 Buf.Append 灌数据。
func (s *Session) Start() {
	s.wg.Add(1)
	go s.readLoop()
}

// OpLock 供上层把「发送+等待」或「AT 全流程」包成一个原子操作。
func (s *Session) OpLock() func() {
	s.opMu.Lock()
	return func() { s.opMu.Unlock() }
}

func (s *Session) setState(state, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
	s.errText = errText
}

func (s *Session) touch() {
	s.mu.Lock()
	s.lastUse = float64(time.Now().UnixNano()) / 1e9
	s.mu.Unlock()
}

// State 返回当前状态。
func (s *Session) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Write 向串口写出数据（线程安全）。RS485 方向翻转由后端在 Write 内部完成。
func (s *Session) Write(wire []byte) (int, error) {
	s.touch()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, mcperrors.New(mcperrors.CodeSessionClosed, "会话已关闭", "用 uart_open 重新建立会话")
	}
	n, err := s.Backend.Write(wire)
	if err != nil {
		return n, err
	}
	s.bytesTX += int64(n)
	s.appendChunk(wire[:n], DirTX)
	return n, nil
}

// appendChunk 把一批字节写入追加日志并投递给采集旁路。
func (s *Session) appendChunk(chunk []byte, dir string) {
	lines := s.Log.Append(chunk, dir)
	if s.Cap != nil {
		s.Cap.Enqueue(chunk, lines)
	}
}

func (s *Session) readLoop() {
	defer s.wg.Done()
	buf := make([]byte, 4096)
	for {
		select {
		case <-s.stop:
			return
		default:
		}
		n, err := s.Backend.Read(buf)
		if n > 0 {
			s.appendChunk(buf[:n], DirRX)
			s.touch()
			logx.Debug("uart_rx", "session", s.ID, "port", s.Port, "bytes", n)
		}
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
			}
			s.setState(StateDead, err.Error())
			logx.Error("uart_read_error", "session", s.ID, "port", s.Port, "detail", err.Error())
			return
		}
	}
}

// Close 关闭会话：先回滚 RS485 方向态，再关句柄，最后停读线程。
func (s *Session) Close() (string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", nil
	}
	s.closed = true
	s.state = StateClosing
	close(s.stop)
	s.mu.Unlock()

	var firstErr string
	if err := s.Backend.RollbackRS485(); err != nil {
		firstErr = err.Error()
		logx.Error("rs485_rollback_failed", "session", s.ID, "port", s.Port, "detail", err.Error())
	}
	if err := s.Backend.Close(); err != nil {
		if firstErr == "" {
			firstErr = err.Error()
		}
		logx.Error("uart_close_error", "session", s.ID, "port", s.Port, "detail", err.Error())
	}
	s.wg.Wait()
	// 收尾：吐出残留半行并排空采集队列，会话关闭后日志文件仍保留。
	if s.Cap != nil {
		s.Cap.Enqueue(nil, s.Log.Flush())
		s.Cap.Close()
	}
	s.setState(StateClosed, firstErr)
	logx.Info("uart_closed", "session", s.ID, "port", s.Port)
	return firstErr, nil
}

// Snapshot 返回会话快照（供多个工具复用）。
func (s *Session) Snapshot() contracts.SessionInfo {
	s.mu.Lock()
	state, errText := s.state, s.errText
	bytesTX, created, lastUse := s.bytesTX, s.created, s.lastUse
	closed := s.closed
	st := s.Backend.GetSettings()
	rs := s.Backend.RS485State()
	s.mu.Unlock()

	lines, lastSeq, bytesRX, _, droppedLines, pendingRX, pendingTX := s.Log.Stats()
	var rawPath, jsonlPath, capErr string
	var capDropped, capBytes int64
	var capEnabled bool
	if s.Cap != nil {
		rawPath, jsonlPath, capErr, capDropped, capBytes, capEnabled = s.Cap.Status()
	}
	now := float64(time.Now().UnixNano()) / 1e9
	alias := ""
	if s.Source == "alias" {
		alias = s.ID
	}
	return contracts.SessionInfo{
		Session: s.ID, Alias: alias, Port: s.Port, Target: s.Target, Source: s.Source,
		State: state,
		Settings: contracts.Settings{
			Baudrate: st.Baudrate, Bytesize: st.Bytesize, Parity: st.Parity,
			Stopbits: st.Stopbits, FlowControl: st.FlowControl, TimeoutS: st.TimeoutS,
		},
		RS485: contracts.RS485Info{
			Mode: string(rs.Mode), AutoDirection: rs.AutoDirection,
			Backend: rs.Backend, Capability: rs.Capability,
			RTSActiveHigh: rs.RTSActiveHigh,
			DelayBeforeMS: rs.DelayBeforeMS, DelayAfterMS: rs.DelayAfterMS,
		},
		BytesRX: bytesRX, BytesTX: bytesTX, DroppedLines: droppedLines,
		Lines: lines, PendingBytes: pendingRX + pendingTX, LastSeq: lastSeq,
		CaptureRaw: rawPath, CaptureJsonl: jsonlPath, CaptureError: capErr,
		CaptureDropped: capDropped, CaptureBytes: capBytes, CaptureEnabled: capEnabled,
		Created: created, LastUsed: lastUse, IdleS: now - lastUse,
		Open: !closed, Error: errText,
	}
}

// StoreConfig 是 Store 的容量与回收参数。
type StoreConfig struct {
	MaxSessions    int
	MaxLogLines    int
	SessionTTLS    int
	ReaperInterval int
	HistorySize    int
	RS485          RS485Config
	Capture        CaptureConfig
}

// Store 管理所有会话（含已关闭的历史记录）。
type Store struct {
	mu      sync.RWMutex
	sess    map[string]*Session
	history []*Session
	cfg     StoreConfig
}

// NewStore 创建会话仓库。
func NewStore(cfg StoreConfig) *Store {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 16
	}
	if cfg.MaxLogLines <= 0 {
		cfg.MaxLogLines = 4096
	}
	if cfg.HistorySize <= 0 {
		cfg.HistorySize = 20
	}
	return &Store{sess: map[string]*Session{}, cfg: cfg}
}

// Inject 登记一个已构造好的会话，供自检 / 测试注入脚本化 Backend 而不碰真实串口。
// 与 NewSession 一样是显式测试注入点；生产路径一律走 Open。
func (st *Store) Inject(s *Session) error {
	if s == nil || s.ID == "" {
		return mcperrors.New(mcperrors.CodeInvalidArg, "注入会话缺少 id", "构造会话时给出会话 id（别名或物理端口名）")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, exists := st.sess[s.ID]; exists {
		return mcperrors.New(mcperrors.CodePortBusy,
			fmt.Sprintf("会话名已被占用：%s", s.ID), "先 uart_close 关掉该会话")
	}
	if len(st.sess) >= st.cfg.MaxSessions {
		return mcperrors.New(mcperrors.CodeSessionLimit, "会话数已达上限", "调大 UART_MCP_MAX_SESSIONS")
	}
	st.sess[s.ID] = s
	return nil
}

// Open 打开一个串口并登记会话。id 由上层给出（别名或物理端口名），即后续工具的 session。
func (st *Store) Open(id, port, target, source string, s Settings, rs RS485Config) (*Session, error) {
	if err := s.Normalize(); err != nil {
		return nil, mcperrors.New(mcperrors.CodeInvalidArg, "串口参数非法", err.Error())
	}
	st.mu.Lock()
	for _, existing := range st.sess {
		if existing.Port == port && !existing.closed {
			used := existing.ID
			st.mu.Unlock()
			return nil, mcperrors.New(mcperrors.CodePortBusy,
				fmt.Sprintf("端口已有会话：%s", port),
				fmt.Sprintf("先 uart_close 关掉 %s，或改用其它端口", used)).WithSession(used)
		}
	}
	if _, exists := st.sess[id]; exists {
		st.mu.Unlock()
		return nil, mcperrors.New(mcperrors.CodePortBusy,
			fmt.Sprintf("会话名已被占用：%s", id),
			fmt.Sprintf("先 uart_close 关掉 %s，或换一个别名", id)).WithSession(id)
	}
	if len(st.sess) >= st.cfg.MaxSessions {
		st.mu.Unlock()
		return nil, mcperrors.New(mcperrors.CodeSessionLimit, "会话数已达上限",
			"uart_close {all:true} 或调大 UART_MCP_MAX_SESSIONS")
	}
	st.mu.Unlock()

	backend := NewBackend()
	if err := backend.Open(port, s); err != nil {
		return nil, mcperrors.From(err).WithDetail(err.Error())
	}
	if s.Mode == ModeRS485 {
		state, err := backend.ApplyRS485(rs)
		if err != nil {
			_ = backend.Close()
			return nil, mcperrors.From(err).WithSession(id)
		}
		logx.Info("rs485_enabled", "session", id, "port", port,
			"backend", state.Backend, "capability", state.Capability)
	}

	log := NewLog(st.cfg.MaxLogLines)
	capture := NewCapture(st.cfg.Capture, id, port)
	sess := NewSession(id, port, target, source, backend, log, capture)
	sess.Start()

	st.mu.Lock()
	st.sess[id] = sess
	st.mu.Unlock()
	logx.Info("uart_opened", "session", id, "port", port, "baud", s.Baudrate, "mode", string(s.Mode))
	return sess, nil
}

// Get 取一个可用会话，并统一处理不存在/已关闭/已死三种情况。
func (st *Store) Get(id string) (*Session, error) {
	st.mu.RLock()
	s, ok := st.sess[id]
	st.mu.RUnlock()
	if !ok {
		return nil, mcperrors.New(mcperrors.CodeSessionNotFound,
			fmt.Sprintf("会话不存在：%s", id), "用 uart_sessions 列出现有会话").WithSession(id)
	}
	switch s.State() {
	case StateClosed, StateClosing:
		return nil, mcperrors.New(mcperrors.CodeSessionClosed,
			"会话已关闭", "用 uart_open 重新建立会话").WithSession(id)
	case StateDead:
		return nil, mcperrors.New(mcperrors.CodeSessionDead,
			"会话读线程已退出", "用 uart_open 重新建立会话").WithSession(id)
	}
	return s, nil
}

// Close 关闭一个会话；返回本就关闭 / 未找到的标记。
func (st *Store) Close(id string) (closed, already, notFound bool, closeErr string, err error) {
	st.mu.Lock()
	s, ok := st.sess[id]
	if ok {
		delete(st.sess, id)
		closeErr, err = s.Close()
		st.history = append(st.history, s)
		if len(st.history) > st.cfg.HistorySize {
			st.history = st.history[len(st.history)-st.cfg.HistorySize:]
		}
		st.mu.Unlock()
		return true, false, false, closeErr, err
	}
	st.mu.Unlock()
	for _, h := range st.history {
		if h.ID == id {
			return false, true, false, "", nil
		}
	}
	return false, false, true, "", nil
}

// CloseAll 关闭全部活动会话。
func (st *Store) CloseAll() ([]string, string) {
	st.mu.Lock()
	ids := make([]string, 0, len(st.sess))
	for id := range st.sess {
		ids = append(ids, id)
	}
	st.mu.Unlock()
	closed := make([]string, 0, len(ids))
	var firstErr string
	for _, id := range ids {
		ok, _, _, ce, _ := st.Close(id)
		if ok {
			closed = append(closed, id)
		}
		if ce != "" && firstErr == "" {
			firstErr = ce
		}
	}
	return closed, firstErr
}

// List 列出会话快照。
func (st *Store) List(includeClosed bool, limit int) ([]contracts.SessionInfo, int, int) {
	st.mu.RLock()
	all := make([]*Session, 0, len(st.sess)+len(st.history))
	for _, s := range st.sess {
		all = append(all, s)
	}
	active := len(st.sess)
	if includeClosed {
		all = append(all, st.history...)
	}
	st.mu.RUnlock()
	total := len(all)
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	out := make([]contracts.SessionInfo, 0, len(all))
	for _, s := range all {
		out = append(out, s.Snapshot())
	}
	return out, total, active
}

// Active 返回活动会话数。
func (st *Store) Active() int {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return len(st.sess)
}

// MaxSessions 返回上限。
func (st *Store) MaxSessions() int { return st.cfg.MaxSessions }

// ReaperIntervalS 返回回收间隔。
func (st *Store) ReaperIntervalS() int { return st.cfg.ReaperInterval }

// StartReaper 启动空闲会话回收；ctx 取消时退出（不自动关闭全部会话）。
func (st *Store) StartReaper(ctx context.Context) {
	interval := st.cfg.ReaperInterval
	if interval <= 0 {
		interval = 15
	}
	ttl := st.cfg.SessionTTLS
	if ttl <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(time.Duration(interval) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				now := time.Now().Unix()
				var stale []string
				st.mu.RLock()
				for id, s := range st.sess {
					s.mu.Lock()
					last := s.lastUse
					s.mu.Unlock()
					if now-int64(last) > int64(ttl) {
						stale = append(stale, id)
					}
				}
				st.mu.RUnlock()
				for _, id := range stale {
					_, _, _, _, _ = st.Close(id)
					logx.Info("session_reaped", "session", id, "ttl_s", ttl)
				}
			}
		}
	}()
}

// Shutdown 关闭全部会话并恢复 RS485 / RTS 状态（进程退出前调用）。
func (st *Store) Shutdown() {
	ids, _ := st.CloseAll()
	logx.Info("store_shutdown", "closed", len(ids))
}
