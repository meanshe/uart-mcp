package cli

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meanshe/uart-mcp/internal/config"
)

// resolveTokenPath 优先级：--token-file > 配置文件 UART_MCP_TOKEN_FILE / 环境变量 > 默认路径。
func resolveTokenPath(cliPath, cfgPath string) string {
	if strings.TrimSpace(cliPath) != "" {
		return config.ExpandHome(cliPath)
	}
	if v := strings.TrimSpace(os.Getenv("UART_MCP_TOKEN_FILE")); v != "" {
		return config.ExpandHome(v)
	}
	if strings.TrimSpace(cfgPath) != "" {
		return config.ExpandHome(cfgPath)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", "uart-mcp.token")
	}
	return filepath.Join(home, ".config", "uart-mcp", "token")
}

// EnsureToken 读取已有 token；不存在时生成并写入（0600，父目录 0700）。
// 配置文件里绝不写 token 明文，只有文件路径。
func EnsureToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		t := strings.TrimSpace(string(b))
		if t != "" {
			return t, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 token 失败: %w", err)
	}
	token := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("创建 token 目录失败: %w", err)
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("写入 token 文件失败: %w", err)
	}
	return token, nil
}

// TokenMatches 恒定时间比较，避免时序侧信道。
func TokenMatches(got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func tokenAuth(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := ""
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			got = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		}
		if got == "" {
			got = r.URL.Query().Get("token")
		}
		if !TokenMatches(got, token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="uart-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func tokenCmd() *cobra.Command {
	var show bool
	cmd := &cobra.Command{
		Use:   "token",
		Short: "生成或显示 HTTP 模式的 Bearer token",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := resolveTokenPath("", "")
			t, err := EnsureToken(path)
			if err != nil {
				return err
			}
			if show {
				fmt.Println(t)
			} else {
				fmt.Printf("token_path: %s\n", path)
				fmt.Println("token 已生成，请通过 Authorization: Bearer <token> 使用")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&show, "show", false, "只输出 token 值，便于脚本捕获")
	return cmd
}
