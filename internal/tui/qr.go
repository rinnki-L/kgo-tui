package tui

import (
	"errors"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/skip2/go-qrcode"
)

// qrQuietStyle 固定用黑白渲染二维码：深色模块用半块字符画成黑块，
// 并用白底保证静区（模块矩阵自带 4 模块静区）。不依赖终端图片协议，
// 16 色终端映射为黑/白仍可辨认。
var qrQuietStyle = lipgloss.NewStyle().
	Background(lipgloss.Color("#FFFFFF")).
	Foreground(lipgloss.Color("#000000"))

// renderQRArt 把登录 URL 编码成模块矩阵，并在同一条调用里生成半块字符画。
// 只在 tea.Cmd 中调用，View 不重新计算。
func renderQRArt(content string) ([][]bool, []string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, nil, errors.New("二维码内容为空")
	}
	code, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return nil, nil, err
	}
	matrix := code.Bitmap()
	return matrix, qrHalfBlocks(matrix), nil
}

// qrHalfBlocks 用 █ / ▀ / ▄ / 空格把两行模块压成一行，保留每个模块的
// 正方形比例；白色静区随背景一起绘制。
func qrHalfBlocks(matrix [][]bool) []string {
	if len(matrix) == 0 {
		return nil
	}
	rows := (len(matrix) + 1) / 2
	art := make([]string, 0, rows)
	for y := 0; y < len(matrix); y += 2 {
		var b strings.Builder
		for x := 0; x < len(matrix[y]); x++ {
			top := matrix[y][x]
			bottom := false
			if y+1 < len(matrix) && x < len(matrix[y+1]) {
				bottom = matrix[y+1][x]
			}
			switch {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		art = append(art, qrQuietStyle.Render(b.String()))
	}
	return art
}
