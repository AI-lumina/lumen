package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"lumen/internal/transcript"
)

// 取会话详情的口径：会话正文可能有几十 MB，10 秒的通用超时不够；流式解码，
// 另设响应体上限防止异常应答把内存吃光。
const (
	transcriptTimeout  = 2 * time.Minute
	transcriptMaxBytes = 256 << 20
)

// TranscriptDetail 是 GET /api/transcripts/{id} 里同步会话用得到的部分：行字段取
// 判断来源、比对版本（Sha256）、写同步标记（Username）与推目录建议（Cwd）要用的几个，
// 外加归一化会话正文。
type TranscriptDetail struct {
	ID         string                       `json:"id"`
	Source     string                       `json:"source"`
	Sha256     string                       `json:"sha256"`
	Username   string                       `json:"username"`
	Cwd        *string                      `json:"cwd"`
	Transcript transcript.UnifiedTranscript `json:"transcript"`
}

// FetchTranscript 取一条会话的详情（Bearer 认证）。非 2xx 返回 *apiError——
// 「不存在」与「无权查看」在服务端是同一个 404。
func FetchTranscript(ctx context.Context, host, token, id string) (*TranscriptDetail, error) {
	path := "/api/transcripts/" + url.PathEscape(id)
	ctx, cancel := context.WithTimeout(ctx, transcriptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizeHost(host)+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		_ = json.Unmarshal(data, &e)
		return nil, &apiError{Status: resp.StatusCode, Code: e.Error}
	}
	var d TranscriptDetail
	if err := json.NewDecoder(io.LimitReader(resp.Body, transcriptMaxBytes)).Decode(&d); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", path, err)
	}
	return &d, nil
}
