package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type indexedFile struct {
	SHA256     string `json:"sha256"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modifiedAt"`
}

type FileIndex struct {
	mu    sync.RWMutex
	path  string
	root  string
	files map[string]indexedFile
}

func OpenFileIndex(path, root string) (*FileIndex, error) {
	index := &FileIndex{
		path:  path,
		root:  root,
		files: make(map[string]indexedFile),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return index, nil
		}
		return nil, err
	}
	var entries []indexedFile
	if err := json.Unmarshal(raw, &entries); err != nil {
		return index, nil
	}
	for _, entry := range entries {
		index.files[hashKey(entry.SHA256, entry.Size)] = entry
	}
	return index, nil
}

func (i *FileIndex) Find(hash string, size int64) (fileListItem, bool) {
	i.mu.RLock()
	entry, ok := i.files[hashKey(hash, size)]
	i.mu.RUnlock()
	if !ok {
		return fileListItem{}, false
	}
	info, err := os.Stat(filepath.Join(i.root, entry.Name))
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		i.Remove(entry.Name)
		return fileListItem{}, false
	}
	return fileListItem{
		Name:       entry.Name,
		Size:       entry.Size,
		ModifiedAt: info.ModTime(),
		URL:        "/files/" + urlPathEscape(entry.Name),
		SHA256:     entry.SHA256,
	}, true
}

func (i *FileIndex) SHAFor(name string) string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, entry := range i.files {
		if entry.Name == name {
			return entry.SHA256
		}
	}
	return ""
}

func (i *FileIndex) Add(item fileListItem) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.files[hashKey(item.SHA256, item.Size)] = indexedFile{
		SHA256:     item.SHA256,
		Name:       item.Name,
		Size:       item.Size,
		ModifiedAt: item.ModifiedAt.Unix(),
	}
	return i.saveLocked()
}

func (i *FileIndex) Remove(name string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for key, entry := range i.files {
		if entry.Name == name {
			delete(i.files, key)
		}
	}
	_ = i.saveLocked()
}

func (i *FileIndex) saveLocked() error {
	entries := make([]indexedFile, 0, len(i.files))
	for _, entry := range i.files {
		entries = append(entries, entry)
	}
	return writeJSONAtomic(i.path, entries)
}
