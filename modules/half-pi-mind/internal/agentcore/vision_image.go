package agentcore

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
)

const (
	visionDirectPassthroughBytes int64 = 4 << 20  // 4 MiB 以下保持原样透传
	visionMaxImageBytes          int64 = 10 << 20 // 单张发送给模型的解码后字节上限
	visionMaxTurnImageBytes      int64 = 20 << 20 // 单轮发送给模型的图片总字节上限
	visionMaxSourceBytes         int64 = 50 << 20 // 从产物服务读取源图片文件的上限
	visionMaxPixels              int64 = 100_000_000
	visionMaxDimension                 = 2048
	visionJPEGQuality                  = 85
	visionFallbackDimension            = 1536
	visionFallbackJPEGQuality          = 75
	maxModelImageBase64Bytes           = 32 << 20
)

func isSupportedVisionMediaType(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// prepareVisionImage 校验图片内容类型并在超过直传阈值时在内存中缩放为 JPEG，绝不修改磁盘产物文件。
func prepareVisionImage(raw []byte, declaredMediaType string) ([]byte, string, bool) {
	if len(raw) == 0 || !isSupportedVisionMediaType(declaredMediaType) {
		return nil, "", false
	}
	if http.DetectContentType(raw) != declaredMediaType {
		return nil, "", false
	}
	if int64(len(raw)) <= visionDirectPassthroughBytes {
		return raw, declaredMediaType, true
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		// 标准库不支持 WebP 解码；若仍在单张上限内则允许原样透传。
		if int64(len(raw)) <= visionMaxImageBytes {
			return raw, declaredMediaType, true
		}
		return nil, "", false
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > visionMaxPixels {
		return nil, "", false
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		if int64(len(raw)) <= visionMaxImageBytes {
			return raw, declaredMediaType, true
		}
		return nil, "", false
	}

	encoded, err := encodeScaledJPEG(src, visionMaxDimension, visionJPEGQuality)
	if err != nil {
		return nil, "", false
	}
	if int64(len(encoded)) > visionDirectPassthroughBytes {
		if smaller, err := encodeScaledJPEG(src, visionFallbackDimension, visionFallbackJPEGQuality); err == nil && len(smaller) < len(encoded) {
			encoded = smaller
		}
	}
	if int64(len(encoded)) > visionMaxImageBytes {
		return nil, "", false
	}
	return encoded, "image/jpeg", true
}

func encodeScaledJPEG(src image.Image, maxDim, quality int) ([]byte, error) {
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	dstW, dstH := fitDimensions(srcW, srcH, maxDim)
	dst := resizeToOpaqueRGBA(src, dstW, dstH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fitDimensions(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		return maxDim, max(1, (h*maxDim+w/2)/w)
	}
	return max(1, (w*maxDim+h/2)/h), maxDim
}

// resizeToOpaqueRGBA 使用双线性插值缩放到目标尺寸，并将透明像素合成为白色背景以适配 JPEG。
func resizeToOpaqueRGBA(src image.Image, dstW, dstH int) *image.RGBA {
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return dst
	}

	if srcW == dstW && srcH == dstH {
		for y := range dstH {
			for x := range dstW {
				dst.SetRGBA(x, y, compositeOnWhite(src.At(bounds.Min.X+x, bounds.Min.Y+y)))
			}
		}
		return dst
	}

	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)
	for y := range dstH {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		if y0 >= srcH-1 {
			y0, y1, fy = srcH-1, srcH-1, 0
		}

		for x := range dstW {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)
			if x0 >= srcW-1 {
				x0, x1, fx = srcW-1, srcW-1, 0
			}

			c00 := compositeOnWhite(src.At(bounds.Min.X+x0, bounds.Min.Y+y0))
			c10 := compositeOnWhite(src.At(bounds.Min.X+x1, bounds.Min.Y+y0))
			c01 := compositeOnWhite(src.At(bounds.Min.X+x0, bounds.Min.Y+y1))
			c11 := compositeOnWhite(src.At(bounds.Min.X+x1, bounds.Min.Y+y1))

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			r := uint8(float64(c00.R)*w00 + float64(c10.R)*w10 + float64(c01.R)*w01 + float64(c11.R)*w11 + 0.5)
			g := uint8(float64(c00.G)*w00 + float64(c10.G)*w10 + float64(c01.G)*w01 + float64(c11.G)*w11 + 0.5)
			b := uint8(float64(c00.B)*w00 + float64(c10.B)*w10 + float64(c01.B)*w01 + float64(c11.B)*w11 + 0.5)
			dst.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return dst
}

func compositeOnWhite(c color.Color) color.RGBA {
	r, g, b, a := c.RGBA()
	if a == 0xffff {
		return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
	}
	// Go Color.RGBA 返回预乘 alpha 的 16-bit 分量，与纯白 (0xffff) 合成公式为 out = c + (0xffff - a)。
	inv := 0xffff - a
	return color.RGBA{
		R: uint8((r + inv) >> 8),
		G: uint8((g + inv) >> 8),
		B: uint8((b + inv) >> 8),
		A: 255,
	}
}
