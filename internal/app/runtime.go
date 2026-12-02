package app

import (
	"io"
	"log"
	"os"
	"path/filepath"
)

var legacyStateEntries = []string{
	".uploads",
	".logs",
	".auth.json",
	".file-index.json",
	".room-id",
}

func migrateLegacyState(fileStorage, runtimeDir string) {
	if samePath(fileStorage, runtimeDir) {
		return
	}
	for _, name := range legacyStateEntries {
		source := filepath.Join(fileStorage, name)
		target := filepath.Join(runtimeDir, name)
		if _, err := os.Stat(source); err != nil {
			continue
		}
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if err := moveOrCopyPath(source, target); err != nil {
			log.Printf("迁移内部状态 %s 失败：%v", name, err)
			continue
		}
		log.Printf("已将 FileDrop 内部状态迁移到运行目录：%s", target)
	}
}

func moveOrCopyPath(source, target string) error {
	if err := os.Rename(source, target); err == nil {
		return nil
	}
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyFile(source, target, info.Mode())
	}
	if err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o750)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return copyFile(path, destination, info.Mode())
	}); err != nil {
		return err
	}
	return os.RemoveAll(source)
}

func copyFile(source, target string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		_ = os.Remove(target)
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}
