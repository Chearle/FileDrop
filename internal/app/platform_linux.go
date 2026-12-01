//go:build linux

package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func protectSecret(value, base string) (string, error) {
	if value == "" {
		return "", nil
	}
	key, err := linuxSecretKey(base)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(value), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func unprotectSecret(encoded, base string) (string, error) {
	key, err := linuxSecretKey(base)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", errors.New("凭据格式无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("凭据格式无效")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func linuxSecretKey(base string) ([]byte, error) {
	path := filepath.Join(base, ".filedrop-secret.key")
	if existing, err := os.ReadFile(path); err == nil {
		if len(existing) != 32 {
			return nil, errors.New("Linux 凭据密钥格式无效")
		}
		return existing, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, fmt.Errorf("保存 Linux 凭据密钥失败：%w", err)
	}
	return key, nil
}

func showErrorDialog(message string) {
	log.Printf("错误：%s", message)
}

func openBrowser(target string) {
	if err := exec.Command("xdg-open", target).Start(); err != nil {
		log.Printf("请在浏览器打开：%s", target)
	}
}

func pickFolder(startDir string) (string, error) {
	command := exec.Command(
		"zenity",
		"--file-selection",
		"--directory",
		"--title=选择 A 主机文件保存文件夹",
		"--filename="+strings.TrimRight(startDir, "/")+"/",
	)
	output, err := command.Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			return "", errFolderPickerCancelled
		}
		return "", errors.New("当前 Linux 环境没有 zenity，请在输入框中直接填写保存路径")
	}
	return strings.TrimSpace(string(output)), nil
}

func launchService(configPath string) error {
	executable, err := executablePath()
	if err != nil {
		return err
	}
	command := exec.Command(executable, "-config", configPath, "-tray")
	command.Dir = filepath.Dir(executable)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	logPath := filepath.Join(filepath.Dir(configPath), "filedrop-launch.log")
	if logFile, openErr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); openErr == nil {
		command.Stdout = logFile
		command.Stderr = logFile
	}
	return command.Start()
}

func runTray(httpServer *http.Server, app *Server, cfg Config, serveErrors <-chan error) {
	err := <-serveErrors
	if err != nil && err != http.ErrServerClosed {
		log.Printf("服务异常退出：%v", err)
	}
}
