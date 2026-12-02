package app

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type setupDirectoryEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func setupDirectoryRoots() []setupDirectoryEntry {
	if runtime.GOOS == "windows" {
		roots := make([]setupDirectoryEntry, 0, 8)
		for drive := 'A'; drive <= 'Z'; drive++ {
			path := string(drive) + `:\`
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				roots = append(roots, setupDirectoryEntry{Name: string(drive) + ":", Path: path})
			}
		}
		return roots
	}
	roots := []setupDirectoryEntry{{Name: "/", Path: "/"}}
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		roots = append(roots, setupDirectoryEntry{Name: "用户目录", Path: home})
	}
	return roots
}

func browseSetupDirectories(rawPath string) (map[string]any, error) {
	current := strings.TrimSpace(rawPath)
	if current == "" {
		return map[string]any{
			"path": "", "parent": "", "entries": setupDirectoryRoots(),
		}, nil
	}
	current = filepath.Clean(current)
	if !filepath.IsAbs(current) {
		return nil, errors.New("文件夹路径必须是绝对路径")
	}
	entries, err := os.ReadDir(current)
	if err != nil {
		return nil, errors.New("无法读取该文件夹，请检查权限")
	}
	directories := make([]setupDirectoryEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		directories = append(directories, setupDirectoryEntry{
			Name: entry.Name(),
			Path: filepath.Join(current, entry.Name()),
		})
	}
	sort.Slice(directories, func(i, j int) bool {
		return strings.ToLower(directories[i].Name) < strings.ToLower(directories[j].Name)
	})
	parent := filepath.Dir(current)
	if samePath(parent, current) {
		parent = ""
	}
	return map[string]any{
		"path": current, "parent": parent, "entries": directories,
	}, nil
}

func handleSetupBrowse(w http.ResponseWriter, r *http.Request) {
	result, err := browseSetupDirectories(r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func handleSetupMkdir(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	defer r.Body.Close()
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Path == "" || request.Name == "" || strings.ContainsAny(request.Name, `\/:*?"<>|`) {
		writeError(w, http.StatusBadRequest, "文件夹名称无效")
		return
	}
	path := filepath.Join(filepath.Clean(request.Path), request.Name)
	if err := os.Mkdir(path, 0o750); err != nil {
		writeError(w, http.StatusBadRequest, "无法创建文件夹")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}
