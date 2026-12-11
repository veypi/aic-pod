package interact

import (
	"bufio"
	"io"
	"strings"
)

// Event 是一帧 SSE（event: 名字 + data: JSON 正文）。
type Event struct {
	Name string
	Data []byte
}

// readSSE 逐帧读取直到 EOF；心跳（: 开头）与注释忽略；未知事件名由调用方忽略
// （前向兼容：客户端遇到未知 type 必须静默忽略）。
// 多行 data 按 SSE 规范以 \n 拼接。
func readSSE(r io.Reader, out chan<- Event) {
	defer close(out)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var name string
	var data []string
	emit := func() {
		if name == "" && len(data) == 0 {
			return
		}
		// 阻塞写不丢帧：调用方负责消费或取消（ctx 断流）。
		out <- Event{Name: name, Data: []byte(strings.Join(data, "\n"))}
		name, data = "", nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			emit()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			name = value
		case "data":
			data = append(data, value)
		}
	}
	emit()
}
