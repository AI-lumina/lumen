package mcpserver

// §17 T7：stdout 纯净。把真实二进制（本测试包）作为子进程拉起，stdin 送
// initialize 与 tools/list，断言 stdout 的每一行都是合法 JSON-RPC，没有任何
// 别的字节。辅助进程模式：LUMEN_MCP_HELPER=1 时 TestMain 直接跑 stdio server。
//
// 注意：SDK 在读到 stdin EOF 时立刻关连接，在途响应会被丢弃——所以本测试
// 逐条发送、逐条读响应，读完才关 stdin（真实 agent 客户端也是这个节奏）。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("LUMEN_MCP_HELPER") == "1" {
		// 子进程：只跑 server（stdin EOF 即退出）。stdout 在此之后只允许
		// 出现协议消息。
		if err := Run(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, "helper:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// wireMsg 是校验用的最小 JSON-RPC 形状。
type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	} `json:"result"`
}

func TestStdoutPure(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$") // 测试一个都不跑：TestMain 已接管
	cmd.Env = append(os.Environ(), "LUMEN_MCP_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = nil // 保持继承，失败时能看到 helper 的报错
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	send := func(msg string) {
		t.Helper()
		if _, err := fmt.Fprintln(stdin, msg); err != nil {
			t.Fatalf("写 stdin：%v", err)
		}
	}
	recv := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("stdout 先于响应关闭")
			}
			return line
		case <-time.After(10 * time.Second):
			t.Fatal("等响应超时")
			return ""
		}
	}
	recvWant := func(wantID string, validate func(wireMsg)) {
		t.Helper()
		line := recv()
		var msg wireMsg
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout 有非 JSON-RPC 行 %q：%v", line, err)
		}
		if msg.JSONRPC != "2.0" || len(msg.ID) == 0 || msg.Method != "" {
			t.Fatalf("不像响应行：%q", line)
		}
		if string(msg.ID) != wantID {
			t.Fatalf("响应 id = %s, want %s（行：%s）", msg.ID, wantID, line)
		}
		if validate != nil {
			validate(msg)
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"pure-test","version":"0"}}}`)
	recvWant("1", nil)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	recvWant("2", func(msg wireMsg) {
		var names []string
		for _, tl := range msg.Result.Tools {
			names = append(names, tl.Name)
		}
		want := "expert_get,expert_get_member,expert_list,expert_read_file,task_attach,task_comment,task_get,task_list,task_update"
		if strings.Join(names, ",") != want {
			t.Fatalf("tools = %v, want %s", names, want)
		}
	})

	// 读完预期响应后收尾：关 stdin，进程应干净退出且没有多余输出。
	_ = stdin.Close()
	rest := ""
	for line := range lines {
		rest += line + "\n"
	}
	if rest != "" {
		t.Fatalf("close 后 stdout 还有字节：\n%s", rest)
	}
}
