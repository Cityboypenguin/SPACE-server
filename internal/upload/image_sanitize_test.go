package upload

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/repository"
)

var trailingZip = []byte("PK\x03\x04\x14\x00secret-archive-payload")

// exifWithGPS は向き（6 = 右に90度）と GPS の欄を持つ APP1 を作る。
func exifWithGPS() []byte {
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8,
		0, 2,
		0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, // Orientation = 6
		0x88, 0x25, 0, 4, 0, 0, 0, 1, 0, 0, 0, 38, // GPS IFD へのポインタ
		0, 0, 0, 0,
	}
	tiff = append(tiff, []byte("GPS 35.6895N 139.6917E home-address")...)
	data := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(data)+2))
	return append(seg, data...)
}

func jpegWithMetadata(t *testing.T) []byte {
	t.Helper()
	base := tinyImage("image/jpeg")
	com := append([]byte{0xFF, 0xFE, 0, 16}, "secret comment"...)
	out := append([]byte{}, base[:2]...)
	out = append(out, exifWithGPS()...)
	out = append(out, com...)
	out = append(out, base[2:]...)
	return append(out, trailingZip...)
}

func TestSanitizeJPEG_RemovesLocationCommentAndTrailingData_KeepsOrientation(t *testing.T) {
	in := jpegWithMetadata(t)
	out, err := sanitizeImage("image/jpeg", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	for _, secret := range []string{"GPS 35.6895N", "secret comment", "secret-archive"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("%q was kept", secret)
		}
	}
	if !bytes.HasSuffix(out, []byte{0xFF, 0xD9}) {
		t.Error("output does not end at EOI")
	}
	i := bytes.Index(out, []byte("Exif\x00\x00"))
	if i < 0 || exifOrientation(out[i+6:]) != 6 {
		t.Error("orientation was not kept")
	}
	if _, _, err := image.Decode(bytes.NewReader(out)); err != nil {
		t.Errorf("cleaned JPEG does not decode: %v", err)
	}
}

func pngChunk(typ string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	out = append(out, typ...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// insertPNGChunk は IHDR の直後にチャンクを差し込む。
func insertPNGChunk(b []byte, chunk []byte) []byte {
	at := 8 + 12 + 13
	out := append([]byte{}, b[:at]...)
	out = append(out, chunk...)
	return append(out, b[at:]...)
}

func TestSanitizePNG_RemovesTextExifAndTrailingData(t *testing.T) {
	in := tinyImage("image/png")
	in = insertPNGChunk(in, pngChunk("tEXt", []byte("Comment\x00secret comment")))
	in = insertPNGChunk(in, pngChunk("eXIf", []byte("MM\x00*GPS 35.6895N")))
	in = insertPNGChunk(in, pngChunk("prVt", []byte("secret-archive")))
	in = append(in, trailingZip...)
	out, err := sanitizeImage("image/png", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if !bytes.Equal(out, tinyImage("image/png")) {
		t.Error("cleaned PNG differs from the original image")
	}
}

// IDAT の中で、圧縮データの後ろに付けたものは落とす。
func TestSanitizePNG_RejectsDataAfterTheCompressedStream(t *testing.T) {
	// IDAT は連結して1本の圧縮データとして読まれるので、2本目の IDAT に入れたものは
	// 圧縮データの終わりの後ろに付いたことになる（表示には影響せず、何でも運べる）。
	in := insertBeforeIEND(tinyImage("image/png"), pngChunk("IDAT", []byte("hidden-after-zlib")))
	if _, err := sanitizeImage("image/png", in); !errors.Is(err, errImageBroken) {
		t.Fatalf("err = %v, want errImageBroken", err)
	}
}

func insertBeforeIEND(b, chunk []byte) []byte {
	at := len(b) - 12
	out := append([]byte{}, b[:at]...)
	out = append(out, chunk...)
	return append(out, b[at:]...)
}

func TestSanitizePNG_RejectsHugeDimensions(t *testing.T) {
	in := tinyImage("image/png")
	binary.BigEndian.PutUint32(in[16:], 50000) // 幅
	binary.BigEndian.PutUint32(in[20:], 50000) // 高さ
	if _, err := sanitizeImage("image/png", in); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("err = %v, want errImageTooLarge", err)
	}
}

func TestSanitizeGIF_RemovesCommentsAndTrailingData(t *testing.T) {
	base := tinyImage("image/gif")
	// 終端（0x3B）の前にコメントと未知のアプリケーション拡張を足し、後ろに ZIP を付ける。
	comment := append([]byte{0x21, 0xFE, 14}, "secret comment"...)
	comment = append(comment, 0)
	app := append([]byte{0x21, 0xFF, 11}, "XMP DataXMP"...)
	app = append(app, 14)
	app = append(app, "secret-archive"...)
	app = append(app, 0)
	in := append([]byte{}, base[:len(base)-1]...)
	in = append(in, comment...)
	in = append(in, app...)
	in = append(in, 0x3B)
	in = append(in, trailingZip...)
	out, err := sanitizeImage("image/gif", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if !bytes.Equal(out, base) {
		t.Error("cleaned GIF differs from the original image")
	}
}

func TestSanitizeWebP_RemovesExifAndTrailingData(t *testing.T) {
	exif := append([]byte("EXIF"), 0, 0, 0, 0)
	payload := []byte("GPS 35.6895N home")
	binary.LittleEndian.PutUint32(exif[4:], uint32(len(payload)))
	exif = append(exif, payload...)
	if len(payload)%2 == 1 {
		exif = append(exif, 0)
	}
	in := append([]byte{}, tinyWebP...)
	in = append(in, exif...)
	binary.LittleEndian.PutUint32(in[4:], uint32(len(in)-8))
	in = append(in, trailingZip...)
	out, err := sanitizeImage("image/webp", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if !bytes.Equal(out, tinyWebP) {
		t.Errorf("cleaned WebP = %q", out)
	}
}

func TestSanitizeImage_LeavesCleanImagesUntouched(t *testing.T) {
	for _, ct := range []string{"image/png", "image/jpeg", "image/gif", "image/webp"} {
		in := tinyImage(ct)
		out, err := sanitizeImage(ct, in)
		if err != nil || !bytes.Equal(out, in) {
			t.Errorf("%s: changed=%v err=%v", ct, !bytes.Equal(out, in), err)
		}
	}
}

// 受け入れでは、整えた画像が置かれ、元のメタデータは公開側に残らない。
func TestAccept_StoresTheCleanedImage(t *testing.T) {
	body := jpegWithMetadata(t)
	key, err := Media.NewStagingKey("42", "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	store := newFakeStore(repository.ObjectInfo{Size: int64(len(body)), ContentType: "image/jpeg", ETag: "etag-1"}, key)
	store.headBytes = body
	final, err := Accept(context.Background(), store, key, Media, "42")
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	put, ok := store.puts[final]
	if !ok {
		t.Fatal("the cleaned image was not stored")
	}
	if bytes.Contains(put, []byte("GPS")) || bytes.Contains(put, []byte("secret")) {
		t.Error("metadata reached the stored image")
	}
	if len(store.copied) != 0 {
		t.Error("the original (uncleaned) image was copied")
	}
	if _, ok := store.objects[key]; ok {
		t.Error("staging object was kept")
	}
	if !strings.HasPrefix(final, "media/42/") {
		t.Errorf("final key = %q", final)
	}
}

// interlacedPNG は 5×3 の 8bit グレースケールを Adam7 で並べた PNG を作る
// （標準ライブラリの書き出しはインターレースに対応していないので手で組む）。
// extra は圧縮データの後ろ（展開すると画像の後ろ）に足すバイト。
func interlacedPNG(t *testing.T, extra []byte) []byte {
	t.Helper()
	const w, h = 5, 3
	pix := func(x, y int) byte { return byte(40*x + 10*y) }
	var raw bytes.Buffer
	for _, p := range [7][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		for y := p[1]; y < h; y += p[3] {
			if p[0] >= w {
				continue
			}
			raw.WriteByte(0) // フィルターなし
			for x := p[0]; x < w; x += p[2] {
				raw.WriteByte(pix(x, y))
			}
		}
	}
	raw.Write(extra)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(raw.Bytes())
	_ = zw.Close()

	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 0, 0, 0, 1) // 8bit・グレー・Adam7
	out := append([]byte{}, pngSignature...)
	out = append(out, pngChunk("IHDR", ihdr)...)
	out = append(out, pngChunk("IDAT", z.Bytes())...)
	return append(out, pngChunk("IEND", nil)...)
}

func TestSanitizePNG_AcceptsInterlaced(t *testing.T) {
	in := interlacedPNG(t, nil)
	img, err := png.Decode(bytes.NewReader(in))
	if err != nil {
		t.Fatalf("fixture does not decode: %v", err)
	}
	if img.Bounds().Dx() != 5 || img.Bounds().Dy() != 3 {
		t.Fatalf("fixture size = %v", img.Bounds())
	}
	out, err := sanitizeImage("image/png", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Error("a clean interlaced PNG was changed")
	}
}

// インターレースでも、画像のぶんより長く展開されるもの（後ろに隠したもの）は断る。
func TestSanitizePNG_RejectsInterlacedWithHiddenData(t *testing.T) {
	in := interlacedPNG(t, []byte("secret-archive"))
	if _, err := sanitizeImage("image/png", in); !errors.Is(err, errImageBroken) {
		t.Fatalf("err = %v, want errImageBroken", err)
	}
}

func TestSanitizeGIF_KeepsAnimationAndLoop(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	frame := func(c uint8) *image.Paletted {
		f := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
		f.SetColorIndex(0, 0, c)
		return f
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image:     []*image.Paletted{frame(0), frame(1), frame(0)},
		Delay:     []int{10, 20, 30},
		LoopCount: 0, // ずっと繰り返す（NETSCAPE2.0 拡張が書かれる）
	}); err != nil {
		t.Fatal(err)
	}
	in := buf.Bytes()
	if !bytes.Contains(in, []byte("NETSCAPE2.0")) {
		t.Fatal("fixture has no loop extension")
	}
	out, err := sanitizeImage("image/gif", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Error("a clean animated GIF was changed")
	}
	g, err := gif.DecodeAll(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("cleaned GIF does not decode: %v", err)
	}
	if len(g.Image) != 3 || g.Delay[2] != 30 || g.LoopCount != 0 {
		t.Errorf("frames=%d delays=%v loop=%d", len(g.Image), g.Delay, g.LoopCount)
	}
}

func riffChunk(fourcc string, data []byte) []byte {
	out := append([]byte(fourcc), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(data)))
	out = append(out, data...)
	if len(data)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

// animatedWebP は VP8X（アニメーションの印つき）・ANIM・ANMF 1枚の WebP を作る。
// exif が空でなければ EXIF チャンクとその印も付ける。
func animatedWebP(canvasW, canvasH int, exif []byte) []byte {
	vp8x := make([]byte, 10)
	vp8x[0] = 0x02 // アニメーション
	if len(exif) > 0 {
		vp8x[0] |= 0x08
	}
	put24 := func(b []byte, v int) { b[0], b[1], b[2] = byte(v), byte(v>>8), byte(v>>16) }
	put24(vp8x[4:], canvasW-1)
	put24(vp8x[7:], canvasH-1)
	anim := []byte{0, 0, 0, 0, 0, 0} // 背景色・繰り返し回数（0 = ずっと）
	anmf := make([]byte, 16)         // 位置 0,0・1×1・表示時間 100ms
	anmf[12] = 100
	anmf = append(anmf, tinyWebP[12:]...) // 1×1 の VP8L チャンク
	body := []byte("WEBP")
	body = append(body, riffChunk("VP8X", vp8x)...)
	body = append(body, riffChunk("ANIM", anim)...)
	body = append(body, riffChunk("ANMF", anmf)...)
	if len(exif) > 0 {
		body = append(body, riffChunk("EXIF", exif)...)
	}
	return append(riffChunk("RIFF", body)[:8], body...)
}

func TestSanitizeWebP_KeepsAnimationDropsExif(t *testing.T) {
	in := animatedWebP(1, 1, []byte("MM\x00*GPS 35.6895N home"))
	out, err := sanitizeImage("image/webp", in)
	if err != nil {
		t.Fatalf("sanitizeImage: %v", err)
	}
	if bytes.Contains(out, []byte("GPS")) {
		t.Error("EXIF was kept")
	}
	if !bytes.Equal(out, animatedWebP(1, 1, nil)) {
		t.Errorf("cleaned WebP = %q", out)
	}
	if out[20]&0x02 == 0 {
		t.Error("animation flag was dropped")
	}
	if out[20]&0x08 != 0 {
		t.Error("EXIF flag was left set")
	}
}

func TestSanitizeWebP_RejectsHugeCanvas(t *testing.T) {
	in := animatedWebP(20000, 20000, nil)
	if _, err := sanitizeImage("image/webp", in); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("err = %v, want errImageTooLarge", err)
	}
}
