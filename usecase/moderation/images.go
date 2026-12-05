package moderation

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// frameMaxSide は判定に送る画像の長辺（moderator は 1024px までしか受けない）。
	frameMaxSide = 512
	// maxGIFFrames は動く GIF から判定に送るコマの数。
	maxGIFFrames = 10
	// maxDecodePixels は読む画像の画素数の上限（受け入れの検査を通ったものだけが来るが、念のため）。
	maxDecodePixels = 50_000_000
	// jpegQuality は判定に送る JPEG の画質。
	jpegQuality = 90
)

// errUnsupportedImage は判定できない形式（SVG など）。
var errUnsupportedImage = errors.New("unsupported image type")

// ImageFrames は保存されている画像を、判定に送る JPEG（長辺 frameMaxSide 以下）にする。
// 動く GIF は最大 maxGIFFrames コマを均等に選ぶ（後ろのコマに隠したものを見落とさないため）。
// 学習用の画面（lab）も前処理を本番と揃えるためにこれを呼ぶ（docs/content-moderation.md）。
func ImageFrames(contentType string, data []byte) ([][]byte, error) {
	var (
		cfg image.Config
		err error
	)
	switch contentType {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	case "image/gif":
		cfg, err = gif.DecodeConfig(bytes.NewReader(data))
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	default:
		return nil, fmt.Errorf("%w: %s", errUnsupportedImage, contentType)
	}
	if err != nil {
		return nil, fmt.Errorf("read the image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxDecodePixels {
		return nil, fmt.Errorf("image is %dx%d, too large to scan", cfg.Width, cfg.Height)
	}

	var imgs []image.Image
	switch contentType {
	case "image/jpeg":
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		imgs = []image.Image{img}
	case "image/png":
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		imgs = []image.Image{img}
	case "image/webp":
		img, err := webp.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		imgs = []image.Image{img}
	case "image/gif":
		g, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		imgs = gifFrames(g)
	}

	out := make([][]byte, 0, len(imgs))
	for _, img := range imgs {
		b, err := encodeFrame(img)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// gifFrames は GIF のコマを重ねて描いた絵を、最大 maxGIFFrames 枚、均等に選んで返す。
// GIF のコマは前のコマとの差分だけのことがあるので、1枚の画布に順に重ねる
// （消し方の指定は「背景に戻す」だけを扱う。判定の目的には十分）。
func gifFrames(g *gif.GIF) []image.Image {
	bounds := image.Rect(0, 0, g.Config.Width, g.Config.Height)
	canvas := image.NewRGBA(bounds)
	draw.Draw(canvas, bounds, image.NewUniform(color.White), image.Point{}, draw.Src)
	want := map[int]bool{}
	for _, i := range spreadIndexes(len(g.Image), maxGIFFrames) {
		want[i] = true
	}
	var out []image.Image
	for i, frame := range g.Image {
		draw.Draw(canvas, frame.Bounds(), frame, frame.Bounds().Min, draw.Over)
		if want[i] {
			snap := image.NewRGBA(bounds)
			copy(snap.Pix, canvas.Pix)
			out = append(out, snap)
		}
		if i < len(g.Disposal) && g.Disposal[i] == gif.DisposalBackground {
			draw.Draw(canvas, frame.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		}
	}
	return out
}

// spreadIndexes は 0..n-1 から最大 k 個を、最初と最後を含めて均等に選ぶ。
func spreadIndexes(n, k int) []int {
	if n <= 0 {
		return nil
	}
	if n <= k {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	if k == 1 {
		return []int{0}
	}
	out := make([]int, k)
	for i := range k {
		out[i] = i * (n - 1) / (k - 1)
	}
	return out
}

// encodeFrame は長辺 frameMaxSide 以下に縮め（拡大はしない）、透明な部分を白にして JPEG にする。
func encodeFrame(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if longest := max(w, h); longest > frameMaxSide {
		w = max(1, w*frameMaxSide/longest)
		h = max(1, h*frameMaxSide/longest)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
