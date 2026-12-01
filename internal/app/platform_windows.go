//go:build windows

package app

import (
	"encoding/base64"
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/sqweek/dialog"
	"golang.org/x/sys/windows"
)

func protectSecret(value, _ string) (string, error) {
	if value == "" {
		return "", nil
	}
	inputBytes := []byte(value)
	input := windows.DataBlob{Size: uint32(len(inputBytes)), Data: &inputBytes[0]}
	var output windows.DataBlob
	description, _ := windows.UTF16PtrFromString("FileDrop")
	if err := windows.CryptProtectData(&input, description, nil, 0, nil, 0, &output); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	data := unsafe.Slice(output.Data, output.Size)
	return base64.StdEncoding.EncodeToString(data), nil
}

func unprotectSecret(encoded, _ string) (string, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(ciphertext) == 0 {
		return "", errors.New("凭据格式无效")
	}
	input := windows.DataBlob{Size: uint32(len(ciphertext)), Data: &ciphertext[0]}
	var output windows.DataBlob
	if err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, 0, &output); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	data := unsafe.Slice(output.Data, output.Size)
	return string(data), nil
}

func showErrorDialog(message string) {
	title, _ := windows.UTF16PtrFromString("FileDrop")
	text, _ := windows.UTF16PtrFromString(message)
	_, _ = windows.MessageBox(0, text, title, 0x00000010)
}

func openBrowser(target string) {
	_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target).Start()
}

func pickFolder(startDir string) (string, error) {
	path, err := dialog.Directory().
		Title("选择 A 主机文件保存文件夹").
		SetStartDir(startDir).
		Browse()
	if err != nil {
		if err == dialog.Cancelled {
			return "", errFolderPickerCancelled
		}
		return "", err
	}
	return path, nil
}

func launchService(configPath string) error {
	executable, err := executablePath()
	if err != nil {
		return err
	}
	command := exec.Command(executable, "-config", configPath, "-tray")
	command.Dir = filepath.Dir(executable)
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
	return command.Start()
}
