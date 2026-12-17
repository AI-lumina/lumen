package api

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// transcriptByIDPath 返回零搬迁路径：BlobDir/transcripts/_by_id/<rowID>.json。
func (s *Server) transcriptByIDPath(rowID string) string {
	return filepath.Join(s.BlobDir, "transcripts", "_by_id", rowID+".json")
}

// transcriptLegacyPath 返回历史按用户分目录路径：BlobDir/transcripts/<userID>/<rowID>.json。
func (s *Server) transcriptLegacyPath(userID, rowID string) string {
	return filepath.Join(s.BlobDir, "transcripts", userID, rowID+".json")
}

// storeTranscriptJSONByID 将 transcript JSON 原文统一落盘到 _by_id/<rowID>.json。
func (s *Server) storeTranscriptJSONByID(rowID, raw string) error {
	p := s.transcriptByIDPath(rowID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(raw), 0o644)
}

// openTranscriptJSON 优先打开 _by_id/<rowID>.json；不存在且 userID 非空时回退历史路径。
func (s *Server) openTranscriptJSON(rowID, userID string) (*os.File, error) {
	f, err := os.Open(s.transcriptByIDPath(rowID))
	if err == nil {
		return f, nil
	}
	if errors.Is(err, os.ErrNotExist) && userID != "" {
		return os.Open(s.transcriptLegacyPath(userID, rowID))
	}
	return nil, err
}

// readTranscriptJSON 通过 openTranscriptJSON 读取整份 transcript JSON 原文并及时关闭句柄。
func (s *Server) readTranscriptJSON(rowID, userID string) ([]byte, error) {
	f, err := s.openTranscriptJSON(rowID, userID)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// replaceTranscriptJSON 读取 _by_id/<fromID>.json 并通过唯一临时文件 + os.Rename 原子替换到 _by_id/<toID>.json。
func (s *Server) replaceTranscriptJSON(fromID, toID string) error {
	if fromID == toID {
		return nil
	}
	data, err := os.ReadFile(s.transcriptByIDPath(fromID))
	if err != nil {
		return err
	}
	dst := s.transcriptByIDPath(toID)
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, toID+".json.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// removeTranscriptJSON 静默清理 _by_id/<rowID>.json 与历史路径（若提供 userID）。
func (s *Server) removeTranscriptJSON(rowID, userID string) {
	_ = os.Remove(s.transcriptByIDPath(rowID))
	if userID != "" {
		_ = os.Remove(s.transcriptLegacyPath(userID, rowID))
	}
}
