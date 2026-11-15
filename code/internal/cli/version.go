package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/meanshe/uart-mcp/internal/version"
)

func versionCmd() *cobra.Command {
	var short bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "输出版本信息",
		RunE: func(cmd *cobra.Command, args []string) error {
			if short {
				fmt.Println(version.Version)
				return nil
			}
			fmt.Printf("uart_mcp %s\ncommit: %s\nbuild:  %s\n",
				version.Version, version.Commit, version.BuildTime)
			return nil
		},
	}
	cmd.Flags().BoolVar(&short, "short", false, "只输出版本号，便于脚本捕获")
	return cmd
}
