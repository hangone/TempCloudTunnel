package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// maxMessageSize 限制单条消息大小，防止异常输入耗尽内存。
const maxMessageSize = 64 << 20

var errMessageTooLarge = errors.New("消息超过大小上限")

// messageReader 逐条读取消息，支持 newline-delimited JSON 与 Content-Length 头格式。
type messageReader struct {
	br       *bufio.Reader
	detected bool
	header   bool
}

func newMessageReader(r io.Reader) *messageReader {
	return &messageReader{br: bufio.NewReaderSize(r, 64*1024)}
}

// next 返回下一条消息正文。流结束时返回 io.EOF。
func (r *messageReader) next() ([]byte, error) {
	for !r.detected {
		head, err := r.br.Peek(1)
		if err != nil {
			return nil, err
		}
		switch head[0] {
		case ' ', '\t', '\r', '\n':
			r.br.Discard(1)
		default:
			r.detected = true
			r.header = looksLikeHeader(head[0])
		}
	}
	if r.header {
		return r.readHeaderMessage()
	}
	for {
		line, err := r.readLine()
		if line = bytes.TrimSpace(line); err != nil || len(line) > 0 {
			return line, err
		}
	}
}

func looksLikeHeader(head byte) bool {
	switch {
	case head == '{' || head == '[' || head == '"' || head == '-':
		return false
	case head >= '0' && head <= '9':
		return false
	case head == 't' || head == 'f' || head == 'n':
		return false
	case head >= 'A' && head <= 'Z', head >= 'a' && head <= 'z':
		return true
	default:
		return false
	}
}

// readLine 读取一行并保留行内容，行尾换行符一并返回。文件末尾无换行符时返回内容与 nil。
func (r *messageReader) readLine() ([]byte, error) {
	var line []byte
	for {
		part, err := r.br.ReadSlice('\n')
		if len(line)+len(part) > maxMessageSize {
			return nil, errMessageTooLarge
		}
		line = append(line, part...)
		if err == nil || len(line) > 0 && errors.Is(err, io.EOF) {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

func (r *messageReader) readHeaderMessage() ([]byte, error) {
	length := -1
	headers := 0
	for {
		line, err := r.readLine()
		if err != nil {
			return nil, err
		}
		text := bytes.TrimRight(line, "\r\n")
		if len(text) == 0 {
			if headers == 0 {
				continue
			}
			break
		}
		headers++
		if headers > 64 {
			return nil, errors.New("消息头数量超过上限")
		}
		key, value, ok := bytes.Cut(text, []byte(":"))
		if !ok {
			return nil, fmt.Errorf("消息头格式无效: %q", text)
		}
		if bytes.EqualFold(bytes.TrimSpace(key), []byte("content-length")) {
			value = bytes.TrimSpace(value)
			length, err = strconv.Atoi(string(value))
			if err != nil || length < 0 {
				return nil, fmt.Errorf("Content-Length 头无效: %q", value)
			}
		}
	}
	if length < 0 {
		return nil, errors.New("消息缺少 Content-Length 头")
	}
	if length > maxMessageSize {
		return nil, fmt.Errorf("Content-Length %d 超过上限 %d 字节", length, maxMessageSize)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r.br, body); err != nil {
		return nil, fmt.Errorf("读取消息正文失败: %w", err)
	}
	return body, nil
}
