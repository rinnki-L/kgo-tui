package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// qrExportName 是导出 PNG 的固定文件名；不把 key/token 写进路径。
const qrExportName = "kugou-login-qr.png"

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

// qrQuietZone 返回模块矩阵四周全是浅色模块的最小圈数。
// skip2 的 Bitmap 自带静区；这里用于测试与布局断言。
func qrQuietZone(matrix [][]bool) int {
	n := len(matrix)
	quiet := 0
	for quiet < n/2 {
		allLight := true
		for i := quiet; i < n-quiet; i++ {
			if matrix[quiet][i] || matrix[n-1-quiet][i] || matrix[i][quiet] || matrix[i][n-1-quiet] {
				allLight = false
				break
			}
		}
		if !allLight {
			break
		}
		quiet++
	}
	return quiet
}

// qrArtModuleGeometry 把半块字符画映射回模块尺寸：每个字符格宽 1 模块、
// 格高 2 模块。返回宽、高（模块）与格宽高比是否为 1:2。
func qrArtModuleGeometry(matrix [][]bool, art []string) (w, h int) {
	if len(matrix) == 0 {
		return 0, 0
	}
	w = len(matrix[0])
	h = (len(matrix) + 1) / 2 * 2
	if len(art) != (len(matrix)+1)/2 {
		h = 0
	}
	return w, h
}

// exportQRPNG 把同一登录 URL 编码成 PNG 并有原子替换到 dir。
// 返回完整路径；权限 0644，文件名固定，不含 key/token。
func exportQRPNG(dir, content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", errors.New("二维码内容为空")
	}
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("未配置二维码导出目录")
	}
	code, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return "", err
	}
	// 负值表示按模块整数倍缩放，包含 4 模块静区。
	data, err := code.PNG(-8)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建二维码目录: %w", err)
	}
	path := filepath.Join(dir, qrExportName)
	tmp, err := os.CreateTemp(dir, ".qr-*.png")
	if err != nil {
		return "", fmt.Errorf("创建二维码临时文件: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", fmt.Errorf("写入二维码: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return "", fmt.Errorf("设置二维码权限: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("关闭二维码文件: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("替换二维码文件: %w", err)
	}
	return path, nil
}
