package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	errUploadFinalizing = errors.New("upload is finalizing")
	errUploadClosed     = errors.New("upload is complete")
)

type uploadManifest struct {
	Version   int       `json:"version"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	ChunkSize int64     `json:"chunkSize"`
	SHA256    string    `json:"sha256"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type UploadSession struct {
	mu          sync.RWMutex
	manifest    uploadManifest
	root        string
	uploadDir   string
	received    []bool
	receivedNum int
	finalizing  bool
}

type UploadStore struct {
	mu        sync.RWMutex
	destMu    sync.Mutex
	root      string
	uploadDir string
	maxSize   int64
	sessions  map[string]*UploadSession
	byHash    map[string]*UploadSession
}

func OpenUploadStore(uploadDir, root string, maxSize int64) (*UploadStore, error) {
	if err := os.MkdirAll(uploadDir, 0o750); err != nil {
		return nil, fmt.Errorf("create upload directory: %w", err)
	}
	store := &UploadStore{
		root:      root,
		uploadDir: uploadDir,
		maxSize:   maxSize,
		sessions:  make(map[string]*UploadSession),
		byHash:    make(map[string]*UploadSession),
	}
	entries, err := os.ReadDir(uploadDir)
	if err != nil {
		return nil, fmt.Errorf("read upload directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		manifestPath := filepath.Join(uploadDir, entry.Name())
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var manifest uploadManifest
		if err := json.Unmarshal(raw, &manifest); err != nil || manifest.ID == "" {
			continue
		}
		session, err := loadUploadSession(uploadDir, root, manifest)
		if err != nil {
			continue
		}
		store.sessions[session.ID()] = session
		store.byHash[hashKey(manifest.SHA256, manifest.Size)] = session
	}
	return store, nil
}

func loadUploadSession(uploadDir, root string, manifest uploadManifest) (*UploadSession, error) {
	dataPath := filepath.Join(uploadDir, manifest.ID+".part")
	info, err := os.Stat(dataPath)
	if err != nil || info.Size() != manifest.Size {
		return nil, errors.New("upload data file is missing or has an unexpected size")
	}
	totalChunks := chunkCount(manifest.Size, manifest.ChunkSize)
	maskLength := (totalChunks + 7) / 8
	mask, err := os.ReadFile(filepath.Join(uploadDir, manifest.ID+".mask"))
	if err != nil {
		return nil, err
	}
	if len(mask) < maskLength {
		return nil, errors.New("upload mask is incomplete")
	}
	received := make([]bool, totalChunks)
	count := 0
	for i := range received {
		if mask[i/8]&(1<<uint(i%8)) != 0 {
			received[i] = true
			count++
		}
	}
	return &UploadSession{
		manifest:    manifest,
		root:        root,
		uploadDir:   uploadDir,
		received:    received,
		receivedNum: count,
	}, nil
}

func (s *UploadStore) CreateOrResume(name string, size, chunkSize int64, hash string) (*UploadSession, bool, error) {
	if size < 0 || size > s.maxSize {
		return nil, false, fmt.Errorf("file size %d exceeds limit %d", size, s.maxSize)
	}
	if chunkSize < 1<<20 {
		chunkSize = 8 << 20
	}
	if chunkSize > 64<<20 {
		chunkSize = 64 << 20
	}

	key := hashKey(hash, size)
	s.mu.RLock()
	existing := s.byHash[key]
	s.mu.RUnlock()
	if existing != nil {
		status := existing.Status()
		if status.Name == name && status.ChunkSize == chunkSize {
			return existing, true, nil
		}
	}

	id, err := newUploadID()
	if err != nil {
		return nil, false, err
	}
	now := time.Now().UTC()
	manifest := uploadManifest{
		Version:   1,
		ID:        id,
		Name:      name,
		Size:      size,
		ChunkSize: chunkSize,
		SHA256:    hash,
		CreatedAt: now,
		UpdatedAt: now,
	}

	dataPath := filepath.Join(s.uploadDir, id+".part")
	dataFile, err := os.OpenFile(dataPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := dataFile.Truncate(size); err != nil {
		dataFile.Close()
		os.Remove(dataPath)
		return nil, false, err
	}
	if err := dataFile.Close(); err != nil {
		os.Remove(dataPath)
		return nil, false, err
	}

	totalChunks := chunkCount(size, chunkSize)
	maskPath := filepath.Join(s.uploadDir, id+".mask")
	maskFile, err := os.OpenFile(maskPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		os.Remove(dataPath)
		return nil, false, err
	}
	if err := maskFile.Truncate(int64((totalChunks + 7) / 8)); err != nil {
		maskFile.Close()
		os.Remove(dataPath)
		os.Remove(maskPath)
		return nil, false, err
	}
	if err := maskFile.Close(); err != nil {
		os.Remove(dataPath)
		os.Remove(maskPath)
		return nil, false, err
	}

	session := &UploadSession{
		manifest:    manifest,
		root:        s.root,
		uploadDir:   s.uploadDir,
		received:    make([]bool, totalChunks),
		receivedNum: 0,
	}
	if err := session.saveManifest(); err != nil {
		os.Remove(dataPath)
		os.Remove(maskPath)
		return nil, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if raced := s.byHash[key]; raced != nil {
		os.Remove(dataPath)
		os.Remove(maskPath)
		return raced, true, nil
	}
	s.sessions[id] = session
	s.byHash[key] = session
	return session, false, nil
}

func (s *UploadStore) Get(id string) (*UploadSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[id]
	return session, ok
}

func (s *UploadStore) GetByHash(hash string, size int64) (*UploadSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.byHash[hashKey(hash, size)]
	return session, ok
}

func (s *UploadSession) ID() string {
	return s.manifest.ID
}

func (s *UploadSession) ChunkBounds(index int) (int64, int64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if index < 0 || index >= len(s.received) {
		return 0, 0, false
	}
	offset := int64(index) * s.manifest.ChunkSize
	length := s.manifest.ChunkSize
	if remaining := s.manifest.Size - offset; remaining < length {
		length = remaining
	}
	return offset, length, true
}

func (s *UploadSession) WriteChunk(index int, offset int64, data []byte) error {
	s.mu.RLock()
	if s.finalizing {
		s.mu.RUnlock()
		return errUploadFinalizing
	}
	if index < 0 || index >= len(s.received) {
		s.mu.RUnlock()
		return errors.New("chunk index out of range")
	}
	alreadyReceived := s.received[index]
	dataPath := filepath.Join(s.uploadDir, s.manifest.ID+".part")
	s.mu.RUnlock()

	if !alreadyReceived {
		file, err := os.OpenFile(dataPath, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		written, writeErr := file.WriteAt(data, offset)
		if writeErr == nil && written != len(data) {
			writeErr = io.ErrShortWrite
		}
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}

	s.mu.Lock()
	if s.finalizing {
		s.mu.Unlock()
		return errUploadFinalizing
	}
	if !s.received[index] {
		if err := s.persistChunkBit(index); err != nil {
			s.mu.Unlock()
			return err
		}
		s.received[index] = true
		s.receivedNum++
		s.manifest.UpdatedAt = time.Now().UTC()
	}
	s.mu.Unlock()
	return nil
}

func (s *UploadSession) persistChunkBit(index int) error {
	maskPath := filepath.Join(s.uploadDir, s.manifest.ID+".mask")
	file, err := os.OpenFile(maskPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	position := int64(index / 8)
	var value [1]byte
	if _, err := file.ReadAt(value[:], position); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	value[0] |= 1 << uint(index%8)
	if _, err := file.WriteAt(value[:], position); err != nil {
		return err
	}
	return nil
}

func (s *UploadSession) Status() uploadStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	received := make([]int, 0, s.receivedNum)
	var receivedBytes int64
	for index, ok := range s.received {
		if !ok {
			continue
		}
		received = append(received, index)
		if index == len(s.received)-1 {
			receivedBytes += s.manifest.Size - int64(index)*s.manifest.ChunkSize
		} else {
			receivedBytes += s.manifest.ChunkSize
		}
	}
	return uploadStatus{
		ID:             s.manifest.ID,
		Name:           s.manifest.Name,
		Size:           s.manifest.Size,
		ChunkSize:      s.manifest.ChunkSize,
		TotalChunks:    len(s.received),
		ReceivedChunks: received,
		ReceivedBytes:  receivedBytes,
		Complete:       s.receivedNum == len(s.received),
		CreatedAt:      s.manifest.CreatedAt,
		UpdatedAt:      s.manifest.UpdatedAt,
	}
}

type finalizedUpload struct {
	File    fileListItem
	Deduped bool
}

type hashMismatchError struct {
	Expected string
	Actual   string
}

func (e *hashMismatchError) Error() string {
	return fmt.Sprintf("SHA-256 mismatch: expected %s, actual %s", e.Expected, e.Actual)
}

func (s *UploadStore) Finalize(session *UploadSession, index *FileIndex) (*finalizedUpload, error) {
	session.mu.Lock()
	if session.finalizing {
		session.mu.Unlock()
		return nil, errors.New("upload is already finalizing")
	}
	if session.receivedNum != len(session.received) {
		session.mu.Unlock()
		return nil, errors.New("upload is incomplete")
	}
	session.finalizing = true
	manifest := session.manifest
	session.mu.Unlock()

	defer func() {
		session.mu.Lock()
		session.finalizing = false
		session.mu.Unlock()
	}()

	dataPath := filepath.Join(s.uploadDir, manifest.ID+".part")
	if err := syncFileData(dataPath); err != nil {
		return nil, err
	}
	actualHash, err := hashFile(dataPath)
	if err != nil {
		return nil, err
	}
	if actualHash != manifest.SHA256 {
		// Leave the task resumable rather than trapping it in a permanently
		// "complete but invalid" state. Re-selecting the file re-uploads all
		// chunks with a clean bitmap.
		if err := session.resetChunks(); err != nil {
			return nil, fmt.Errorf("reset corrupt upload: %w", err)
		}
		return nil, &hashMismatchError{Expected: manifest.SHA256, Actual: actualHash}
	}

	s.destMu.Lock()
	defer s.destMu.Unlock()

	if item, ok := index.Find(manifest.SHA256, manifest.Size); ok {
		s.removeSession(session)
		return &finalizedUpload{File: item, Deduped: true}, nil
	}

	finalName, err := nextAvailableName(s.root, manifest.Name)
	if err != nil {
		return nil, err
	}
	finalPath := filepath.Join(s.root, finalName)
	if err := os.Rename(dataPath, finalPath); err != nil {
		return nil, err
	}
	info, err := os.Stat(finalPath)
	if err != nil {
		return nil, err
	}
	item := fileListItem{
		Name:       finalName,
		Size:       info.Size(),
		ModifiedAt: info.ModTime(),
		URL:        "/files/" + urlPathEscape(finalName),
		SHA256:     actualHash,
	}
	if err := index.Add(item); err != nil {
		// The file itself is already safely renamed into storage. A failed
		// index write only disables instant-upload lookup, so do not report the
		// whole transfer as failed.
		log.Printf("index finalized file %q: %v", finalName, err)
	}
	s.removeSession(session)
	return &finalizedUpload{File: item}, nil
}

func syncFileData(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func (s *UploadSession) resetChunks() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maskPath := filepath.Join(s.uploadDir, s.manifest.ID+".mask")
	maskFile, err := os.OpenFile(maskPath, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	if err := maskFile.Truncate(int64((len(s.received) + 7) / 8)); err != nil {
		maskFile.Close()
		return err
	}
	if err := maskFile.Sync(); err != nil {
		maskFile.Close()
		return err
	}
	if err := maskFile.Close(); err != nil {
		return err
	}
	for index := range s.received {
		s.received[index] = false
	}
	s.receivedNum = 0
	s.manifest.UpdatedAt = time.Now().UTC()
	return s.saveManifest()
}

func (s *UploadStore) removeSession(session *UploadSession) {
	s.mu.Lock()
	delete(s.sessions, session.manifest.ID)
	key := hashKey(session.manifest.SHA256, session.manifest.Size)
	if s.byHash[key] == session {
		delete(s.byHash, key)
	}
	s.mu.Unlock()

	os.Remove(filepath.Join(s.uploadDir, session.manifest.ID+".part"))
	os.Remove(filepath.Join(s.uploadDir, session.manifest.ID+".mask"))
	os.Remove(filepath.Join(s.uploadDir, session.manifest.ID+".json"))
}

func (s *UploadSession) saveManifest() error {
	path := filepath.Join(s.uploadDir, s.manifest.ID+".json")
	return writeJSONAtomic(path, s.manifest)
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func writeJSONAtomic(path string, value any) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".writing-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	encoder := json.NewEncoder(temp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func newUploadID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func chunkCount(size, chunkSize int64) int {
	if size == 0 {
		return 0
	}
	return int((size + chunkSize - 1) / chunkSize)
}

func hashKey(hash string, size int64) string {
	return strings.ToLower(hash) + ":" + strconv.FormatInt(size, 10)
}

func parseChunkIndex(value string) (int, error) {
	index, err := strconv.Atoi(value)
	if err != nil || index < 0 {
		return 0, errors.New("invalid chunk index")
	}
	return index, nil
}

func urlPathEscape(name string) string {
	var builder strings.Builder
	for _, char := range []byte(name) {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.' || char == '~' {
			builder.WriteByte(char)
		} else {
			builder.WriteString(fmt.Sprintf("%%%02X", char))
		}
	}
	return builder.String()
}

func nextAvailableName(root, requested string) (string, error) {
	candidate := requested
	ext := filepath.Ext(requested)
	stem := strings.TrimSuffix(requested, ext)
	for counter := 1; counter < 10000; counter++ {
		_, err := os.Stat(filepath.Join(root, candidate))
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, counter, ext)
	}
	return "", errors.New("too many files with the same name")
}
