package app

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

type helpPage struct {
	writer io.Writer
	width  int
}

func newHelpPage(writer io.Writer) helpPage {
	width, _ := strconv.Atoi(os.Getenv("COLUMNS"))
	if file, ok := writer.(*os.File); ok {
		if columns, _, err := term.GetSize(int(file.Fd())); err == nil && columns > 0 {
			width = columns
		}
	}
	if width <= 0 {
		width = 80
	}
	return helpPage{writer, min(80, max(40, width))}
}

func (page helpPage) title() {
	if page.width < 52 {
		fmt.Fprintln(page.writer, "TempCloudTunnel  腾讯云 SOCKS5 和 SSH")
		return
	}
	page.line("TempCloudTunnel", "腾讯云临时 SOCKS5 代理和 SSH 终端")
}

func (page helpPage) line(first string, more ...string) {
	line := first
	indent := ""
	if strings.HasPrefix(first, "  ") {
		indent = "  "
	}
	for _, part := range more {
		if displayWidth(line)+2+displayWidth(part) > page.width {
			fmt.Fprintln(page.writer, line)
			line = indent + part
			continue
		}
		line += "  " + part
	}
	fmt.Fprintln(page.writer, line)
}

func (page helpPage) task(label string, names ...string) {
	line := "  " + label
	indent := displayWidth(line) + 2
	column := indent
	for _, name := range names {
		command := "tct " + name
		if column+len(command) > page.width {
			fmt.Fprintln(page.writer, line)
			line = ""
			column = indent
		}
		line += strings.Repeat(" ", column-displayWidth(line)) + command
		if column == indent {
			column += 16
		} else {
			column += max(14, len(command)+2)
		}
	}
	fmt.Fprintln(page.writer, line)
}

func (page helpPage) rows(rows textRows) {
	width := 0
	for _, row := range rows {
		width = max(width, displayWidth(row[0]))
	}
	for _, row := range rows {
		gap := strings.Repeat(" ", width-displayWidth(row[0])+2)
		if width+4+displayWidth(row[1]) > page.width {
			gap = "\n    "
		}
		fmt.Fprintln(page.writer, "  "+row[0]+gap+row[1])
	}
}

func (page helpPage) globalFlags() {
	if page.width < 72 {
		fmt.Fprintln(page.writer, `全局选项：--help，-h  --version
  --text --json  --output auto|text|json
  --config PATH  --state-dir PATH
  --credentials PATH`)
		return
	}
	fmt.Fprintln(page.writer, `全局选项：--help，-h  --version  --text  --json  --output auto|text|json
          --config PATH  --state-dir PATH  --credentials PATH`)
}

func (page helpPage) examples(examples []string) {
	if len(examples) == 0 {
		return
	}
	fmt.Fprintln(page.writer, "\n示例")
	for _, example := range examples {
		fmt.Fprintln(page.writer, "  "+example)
	}
}

func (page helpPage) flags(title string, flags []flagSpec) {
	fmt.Fprintln(page.writer, "\n"+title)
	var rows textRows
	for _, flag := range flags {
		name := "--" + flag.Name
		if flag.Short != "" {
			name += "，-" + flag.Short
		}
		if flag.Value != "" {
			name += " " + flag.Value
		}
		description := flagDescriptions[flag.Name]
		if description == "" {
			description = flag.Description
		}
		if flag.Name == "force" && displayWidth(description)+4 > page.width {
			description = "覆盖凭据并重置配置"
		}
		if flag.Default != "" {
			value := "默认 " + flag.Default
			if displayWidth(description)+displayWidth(value)+6 > page.width {
				description += "\n    " + value
			} else {
				description += "，" + value
			}
		}
		rows = append(rows, [2]string{name, description})
	}
	page.rows(rows)
}

var flagDescriptions = map[string]string{
	"max-hourly":          "每小时上限（元）",
	"ttl":                 "时长，如 30m 或 2h",
	"zone":                "可用区，需 --region",
	"image-id":            "镜像，需 --region",
	"name":                "自动加 TempCloudTunnel- 前缀",
	"bandwidth":           "带宽",
	"no-proxy":            "只创建实例",
	"listen-host":         "监听地址",
	"listen-port":         "监听端口",
	"ssh-source":          "SSH 来源 IPv4/CIDR",
	"security-group-id":   "复用安全组，需 --region",
	"ssh-bind-address":    "本机 IPv4",
	"accept-new-host-key": "记录新主机键，默认开启",
	"wait-timeout":        "实例、SSH 和代理就绪",
	"stream":              "实时输出，优先于 JSON",
	"shell":               "sh/bash/zsh/fish/powershell/pwsh",
	"client":              "codex、claude 或 agents",
	"project":             "使用当前项目的 .agents 目录",
	"print-config":        "打印客户端配置",
	"non-interactive":     "从参数读取凭据",
	"url":                 "出口 IP 查询地址",
}
