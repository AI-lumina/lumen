package main

import (
	"bytes"
	"strings"
	"testing"

	"lumen/internal/pull"
)

// parsePullArgs：`--cwd` 写在会话 id 前后都要认（文档形态是写在后面）。
func TestParsePullArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantID  string
		wantCwd string
		wantErr bool
	}{
		{"只有 id", []string{"row-1"}, "row-1", "", false},
		{"--cwd 在后（文档形态）", []string{"row-1", "--cwd", `C:\work`}, "row-1", `C:\work`, false},
		{"--cwd 在前", []string{"--cwd", `C:\work`, "row-1"}, "row-1", `C:\work`, false},
		{"--cwd= 形态", []string{"row-1", `--cwd=C:\work`}, "row-1", `C:\work`, false},
		{"--cwd 后面没值", []string{"row-1", "--cwd"}, "", "", true},
		{"没有参数", nil, "", "", true},
		{"多了位置参数", []string{"a", "b"}, "", "", true},
		{"未知 flag", []string{"row-1", "--nope"}, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id, cwd, err := parsePullArgs(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parsePullArgs(%v) 应报错", c.args)
				}
				return
			}
			if err != nil || id != c.wantID || cwd != c.wantCwd {
				t.Fatalf("parsePullArgs(%v) = %q, %q, %v", c.args, id, cwd, err)
			}
		})
	}
}

// pickSuggestion：没给 --cwd 时怎么从目录建议里定目录。
func TestPickSuggestion(t *testing.T) {
	a := pull.Suggestion{Cwd: `C:\work\a`, Reason: "own-path"}
	b := pull.Suggestion{Cwd: `C:\work\b`, Reason: "same-repo"}
	cases := []struct {
		name    string
		pv      *pull.Preview
		want    string
		wantErr string
	}{
		{"恰好一个就用它", &pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a}}, `C:\work\a`, ""},
		{"没有候选：要求 --cwd", &pull.Preview{Supported: true}, "", "--cwd"},
		{"多个候选：列出来要求 --cwd", &pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a, b}}, "", "--cwd"},
		{"来源不支持", &pull.Preview{Supported: false, Source: "claude-code", Reason: pull.CodeSourceUnsupported}, "", "只支持 Codex 会话"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := pickSuggestion(c.pv)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v，期望含 %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("pickSuggestion = %q, %v，期望 %q", got, err, c.want)
			}
		})
	}
	// 多个候选时全部列出来，带上原因标签。
	_, err := pickSuggestion(&pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a, b}})
	for _, want := range []string{`C:\work\a`, "会话原目录", `C:\work\b`, "同一仓库"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("候选列表里缺 %q：\n%v", want, err)
		}
	}
}

func TestPrintPullResult(t *testing.T) {
	var buf bytes.Buffer
	printPullResult(&buf, &pull.Result{
		ThreadID: "019b-x", Path: `C:\c\s\rollout-x.jsonl`, Cwd: `C:\work\a`, ResumeCommand: "codex resume 019b-x",
		Notes: []string{"图片 2 张未同步"}, SyncedAt: "2026-12-10T12:00:00+08:00",
	})
	for _, want := range []string{"已同步到本机 Codex", "codex resume 019b-x", `C:\work\a`, `C:\c\s\rollout-x.jsonl`, "图片 2 张未同步", "作为你的会话上传"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("输出里缺 %q：\n%s", want, buf.String())
		}
	}
	buf.Reset()
	printPullResult(&buf, &pull.Result{ThreadID: "019b-x", ResumeCommand: "codex resume 019b-x", AlreadySynced: true, Notes: []string{}})
	if !strings.Contains(buf.String(), "已经同步过") {
		t.Fatalf("幂等结果应说明没有重复写入：\n%s", buf.String())
	}
}
