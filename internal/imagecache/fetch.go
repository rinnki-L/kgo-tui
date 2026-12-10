package imagecache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"strings"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// fetch 下载并解码图片。返回的 image.Image 只读，可能被多个等待者共享。
func (c *Cache) fetch(ctx context.Context, rawURL string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrInvalidRequest, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "image/*")

	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w：%v", ErrFetch, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w：HTTP %s", ErrHTTPStatus, resp.Status)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		mediaType, _, _ := mime.ParseMediaType(ct)
		if mediaType != "" && !strings.HasPrefix(mediaType, "image/") {
			return nil, fmt.Errorf("%w：Content-Type %s", ErrNotImage, mediaType)
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxDown+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w：%v", ErrFetch, err)
	}
	if int64(len(body)) > c.maxDown {
		return nil, fmt.Errorf("%w：超过 %d 字节", ErrTooLarge, c.maxDown)
	}

	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		if errors.Is(err, image.ErrFormat) {
			return nil, fmt.Errorf("%w：无法识别图片格式", ErrNotImage)
		}
		return nil, fmt.Errorf("%w：%v", ErrDecode, err)
	}
	return img, nil
}
