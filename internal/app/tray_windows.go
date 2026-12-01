//go:build windows

package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/getlantern/systray"
	"github.com/sqweek/dialog"

	brandassets "filedrop/assets"
)

func runTray(httpServer *http.Server, app *Server, cfg Config, serveErrors <-chan error) {
	var reconfigure atomic.Bool
	systray.Run(func() {
		systray.SetIcon(brandassets.Icon)
		systray.SetTooltip(trayTooltip(cfg.Mode))
		openPage := systray.AddMenuItem("打开管理页面", "在浏览器中打开 FileDrop")
		openData := systray.AddMenuItem("打开数据文件夹", "打开固定存放目录")
		var reconfigureItem *systray.MenuItem
		if cfg.ConfigFile != "" {
			reconfigureItem = systray.AddMenuItem("重新配置", "重新选择角色、密码和保存位置")
		}
		systray.AddSeparator()
		quit := systray.AddMenuItem("退出 FileDrop", "停止服务并退出托盘")

		go func() {
			for {
				select {
				case <-openPage.ClickedCh:
					openBrowser("http://127.0.0.1:7066")
				case <-openData.ClickedCh:
					_ = exec.Command("explorer.exe", app.StorageDir()).Start()
				case <-itemChannel(reconfigureItem):
					confirmed := dialog.Message(
						"重新配置会停止当前服务。\n\n已接收文件不会删除，也不会自动迁移到新目录。\n\n继续吗？",
					).Title("FileDrop 重新配置").YesNo()
					if confirmed {
						reconfigure.Store(true)
						systray.Quit()
						return
					}
				case <-quit.ClickedCh:
					systray.Quit()
					return
				case err := <-serveErrors:
					if err != nil && err != http.ErrServerClosed {
						log.Printf("服务器异常退出：%v", err)
					}
					systray.Quit()
					return
				}
			}
		}()
	}, func() {
		app.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
		if reconfigure.Load() {
			_ = os.Remove(cfg.ConfigFile)
			_ = os.Remove(filepath.Join(cfg.StorageDir, ".auth.json"))
			time.Sleep(600 * time.Millisecond)
			if executable, err := os.Executable(); err == nil {
				if err := exec.Command(executable).Start(); err != nil {
					showErrorDialog("无法打开配置向导：" + err.Error())
				}
			}
		}
	})
}

func itemChannel(item *systray.MenuItem) <-chan struct{} {
	if item == nil {
		return make(chan struct{})
	}
	return item.ClickedCh
}

func trayTooltip(mode string) string {
	label := "本地模式"
	if mode == "host" {
		label = "A 主机"
	} else if mode == "signal" {
		label = "C 信令端"
	}
	return fmt.Sprintf("FileDrop · %s · 端口 7066", label)
}
