package redact

// AttachmentRejection 是附件被闸门拒绝的原因。只报规则与行号，绝不回显内容。
type AttachmentRejection struct {
	Reason string `json:"reason"`
	Line   int    `json:"line,omitempty"`
}

// CheckAttachment 是任务附件的脱敏闸门（协作设计 §10.3）：文件名命中敏感文件规则时整个文件
// 拒绝（Line 为 0），否则按行跑密钥正则，报告第一处命中的行号。
//
// 两处调用、一份实现：网页上传在服务端过；lumen mcp 的 task_attach 在客户端先过一遍，
// 密钥不离开本机。通过时返回 nil。
func CheckAttachment(name string, data []byte) *AttachmentRejection {
	hits := MatchFileBytes(name, data)
	if len(hits) == 0 {
		return nil
	}
	return &AttachmentRejection{Reason: hits[0].Reason, Line: hits[0].Line}
}
