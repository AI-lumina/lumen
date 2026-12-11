package pull

import (
	"fmt"
	"net/http"

	"lumen/internal/client"
)

// 同步失败的错误码（壳的本机端点原样放进应答的 error 字段，前端据码给人话）。
const (
	CodeBadRequest        = "bad_request"
	CodeNotLoggedIn       = "not_logged_in"
	CodeNotFound          = "not_found"
	CodeSourceUnsupported = "source_unsupported"
	CodeTooLarge          = "too_large"
	CodeEmpty             = "empty_transcript"
	CodeDirNotFound       = "dir_not_found"
	CodeNoCodexHome       = "codex_home_missing"
	CodeAlreadyExists     = "already_exists"
	CodeServerError       = "server_error"
	CodeUnreachable       = "server_unreachable"
	CodeInternal          = "internal"
)

// Error 是带错误码、HTTP 状态与人话的失败。CLI 只打印 Message；壳的本机端点把
// Status / Code / Message 原样变成应答。
type Error struct {
	Status  int
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s（%v）", e.Message, e.Err)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func fail(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func internalErr(message string, err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal, Message: message, Err: err}
}

// fetchError 把取会话时的失败翻译成同步的错误：服务端的应答按状态码归类
// （「不存在」与「无权查看」在服务端是同一个 404），其余是连不上。
func fetchError(err error) *Error {
	status, code, ok := client.APIErrorStatus(err)
	switch {
	case ok && status == http.StatusNotFound:
		return fail(http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	case ok && status == http.StatusUnauthorized:
		return fail(http.StatusUnauthorized, CodeNotLoggedIn, "登录已失效，请重新登录")
	case ok:
		return fail(http.StatusBadGateway, CodeServerError, fmt.Sprintf("服务器返回 %d %s", status, code))
	default:
		return &Error{Status: http.StatusBadGateway, Code: CodeUnreachable, Message: "连不上服务器", Err: err}
	}
}
