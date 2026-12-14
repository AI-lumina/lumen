package transcript

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// FeedLines 给出的行与按 "\n" 切分一致（保留行尾换行；去掉空白后逐行相等），
// 各种结尾形态都要对：没有结尾换行、连续空行、CRLF、空输入。
func TestFeedLinesMatchesSplit(t *testing.T) {
	for _, in := range []string{"", "\n", "a", "a\n", "a\nb", "a\nb\n", "\n\n\n", "a\r\nb\r\n", " 中文 \n{x}"} {
		var got []string
		err := FeedLines(strings.NewReader(in), func(line []byte) {
			// FeedLines 把空行也传进来；这里和参照一样只比非空行。
			if s := string(bytes.TrimSpace(line)); s != "" {
				got = append(got, s)
			}
		})
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		var want []string
		for raw := range bytes.SplitSeq([]byte(in), []byte("\n")) {
			if s := string(bytes.TrimSpace(raw)); s != "" {
				want = append(want, s)
			}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: lines = %q, want %q", in, got, want)
		}
	}
}

// 行尾换行符保留在行里（与按 "\n" 切分一致），最后一行没有就不添。
func TestFeedLinesKeepsNewline(t *testing.T) {
	var got []string
	if err := FeedLines(strings.NewReader("a\nbb\nccc"), func(line []byte) { got = append(got, string(line)) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "") != "a\nbb\nccc" || len(got) != 3 {
		t.Fatalf("lines = %q", got)
	}
}

// 比读缓冲长得多的行（几百 KB）要原样给出，不能被截断或拆开。
func TestFeedLinesVeryLongLine(t *testing.T) {
	long := strings.Repeat("x", 10*lineReadBuf) + "-end"
	in := "first\n" + long + "\nlast\n"
	var got []string
	if err := FeedLines(strings.NewReader(in), func(line []byte) { got = append(got, string(line)) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[1] != long+"\n" {
		t.Fatalf("long line broken: %d lines, len(line2) = %d", len(got), len(got[1]))
	}
}

// 行缓冲跨行复用：第一次 feed 拿到的切片，到第二次 feed 时内容已经是下一行了。
// 这正是「切片只在这次调用期间有效」这条契约的由来——留了它就会读到别的行。
func TestFeedLinesReusesBuffer(t *testing.T) {
	var first []byte
	calls := 0
	_ = FeedLines(strings.NewReader("aaaaaaaa\nbbbbbbbb\n"), func(line []byte) {
		if calls == 0 {
			first = line
		}
		calls++
	})
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if string(first) != "bbbbbbbb\n" {
		t.Fatalf("the first line's slice was overwritten with the second line? got %q", first)
	}
}

// 读到一半出错：出错之前的行照样喂到，错误原样返回。
func TestFeedLinesReadError(t *testing.T) {
	boom := errors.New("boom")
	var got []string
	err := FeedLines(io.MultiReader(strings.NewReader("a\nb\n"), errReader{boom}), func(line []byte) {
		got = append(got, string(bytes.TrimSpace(line)))
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("lines before the error = %q", got)
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
