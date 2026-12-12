package transcript

import (
	"bufio"
	"io"
)

// lineReadBuf 是逐行读取的块大小：读文件 / 边读边解压都按这个粒度来。
const lineReadBuf = 64 << 10

// FeedLines 逐行读取 JSONL 文本流，每行调用一次 feed（行尾的换行符保留，与按
// "\n" 切分的结果一致；空行照样传入）。
//
// 行缓冲跨行复用：内存占用取决于最长的一行，而不是整个文件，每行只从读缓冲
// 拷贝一次。代价是传给 feed 的切片只在这一次调用期间有效——feed 不得保留它
// （encoding/json 解码出来的字符串与 json.RawMessage 字段都是解码器自己拷贝
// 的，不受影响）。会话文件动辄上百 MB，而转换真正留下的只是其中一小部分，
// 没必要先把整份读进内存。
func FeedLines(r io.Reader, feed func(line []byte)) error {
	br := bufio.NewReaderSize(r, lineReadBuf)
	var buf []byte
	for {
		buf = buf[:0]
		var err error
		for {
			chunk, rerr := br.ReadSlice('\n')
			buf = append(buf, chunk...)
			if rerr == nil {
				break
			}
			if rerr == bufio.ErrBufferFull {
				continue // 这一行比读缓冲还长：接着读，行缓冲会按需增长
			}
			err = rerr // io.EOF 或读错误
			break
		}
		if len(buf) > 0 {
			feed(buf)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
