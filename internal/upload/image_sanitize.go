package upload

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image"
	_ "image/gif"  // DecodeConfig 用
	_ "image/jpeg" // DecodeConfig 用
	_ "image/png"  // DecodeConfig 用
	"io"

	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
)

// 画像の受け入れで、配る前に余計なものを取り除く。
//
// # 何を防ぎたいか
//
//   - **抱き合わせ**: 画像の終わり（JPEG の EOI、PNG の IEND、GIF の終端、WebP の
//     RIFF の大きさ）の後ろに ZIP などを付けても、ブラウザーは画像として表示する。
//     先頭だけを見る形式の判定（sniff.go）は通るので、画像の置き場が任意のファイルの
//     配布場所になる。メタデータの欄（JPEG の APP・COM、PNG の tEXt など）も同じく
//     何でも入れられる。
//   - **位置情報**: スマートフォンの写真には撮影場所の緯度経度（EXIF）が入っている。
//     そのまま配ると、見た人が投稿者の自宅などを割り出せる。
//
// # どうするか
//
// 画像の形式ごとに区切り（セグメント・チャンク・ブロック）を読み、表示に要るものだけを
// 残して並べ直す。画素はデコードも再圧縮もしない（画質を落とさず、CPU も使わない）。
// JPEG の向き（EXIF の Orientation）だけは残す。消すとスマートフォンの縦写真が
// 横倒しで表示される。
//
// 画素のデータそのもの（JPEG のエントロピー符号、GIF の LZW）に埋め込まれたものは
// 見分けられない。PNG だけは圧縮データが画像の大きさぶんちょうどで終わることを
// 確かめる（zlib の後ろに付けたデータを落とす）。
//
// SVG はテキストなのでここでは触らない（配信の attachment と別ホストで受ける。
// docs/user-content-serving.md）。

const (
	// maxImageSide / maxImagePixels は画像の縦横の上限。ファイルは小さくても縦横が
	// 巨大な画像（展開すると数GB）で、表示する側のブラウザーやサーバーを止めさせない。
	// 4800万画素のスマートフォンの写真（8064×6048）は通る。
	maxImageSide   = 16384
	maxImagePixels = 64 * 1024 * 1024
	// maxICCBytes は残す色の設定（ICC プロファイル）の合計の上限。実際は数KB〜数百KB。
	maxICCBytes = 2 * mb
)

var (
	errImageBroken   = apperr.InvalidInput("画像ファイルが壊れているか、対応していない形式です")
	errImageTooLarge = apperr.InvalidInput("画像の縦横が大きすぎます（1辺16384ピクセル・6400万画素まで）")
)

// sanitizeImage は b から表示に要らないものを取り除いた画像を返す。取り除くものが
// 無ければ b と同じ中身を返す。対応していない種別（SVG など）はそのまま返す。
func sanitizeImage(contentType string, b []byte) ([]byte, error) {
	var (
		out []byte
		err error
	)
	switch contentType {
	case "image/jpeg":
		out, err = sanitizeJPEG(b)
	case "image/png":
		out, err = sanitizePNG(b)
	case "image/gif":
		out, err = sanitizeGIF(b)
	case "image/webp":
		out, err = sanitizeWebP(b)
		if err == nil {
			err = checkWebPSize(out)
		}
		return out, err
	default:
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		return nil, errImageBroken
	}
	if err := checkImageSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return out, nil
}

func checkImageSize(w, h int) error {
	if w < 1 || h < 1 {
		return errImageBroken
	}
	if w > maxImageSide || h > maxImageSide || int64(w)*int64(h) > maxImagePixels {
		return errImageTooLarge
	}
	return nil
}

// --- JPEG ------------------------------------------------------------------

func sanitizeJPEG(b []byte) ([]byte, error) {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return nil, errImageBroken
	}
	var (
		jfif        []byte
		body        []byte
		orientation uint16
		iccTotal    int
	)
	pos := 2
	for {
		if pos >= len(b) || b[pos] != 0xFF {
			return nil, errImageBroken
		}
		for pos < len(b) && b[pos] == 0xFF { // 詰め物の 0xFF
			pos++
		}
		if pos >= len(b) {
			return nil, errImageBroken
		}
		m := b[pos]
		pos++
		switch {
		case m == 0xD9: // EOI。後ろに付いているものは捨てる。
			out := make([]byte, 0, len(b))
			out = append(out, 0xFF, 0xD8)
			out = append(out, jfif...)
			if orientation >= 2 && orientation <= 8 {
				out = append(out, exifOrientationSegment(orientation)...)
			}
			out = append(out, body...)
			return append(out, 0xFF, 0xD9), nil
		case m >= 0xD0 && m <= 0xD7, m == 0x01: // 長さを持たない印
			body = append(body, 0xFF, m)
			continue
		}
		if pos+2 > len(b) {
			return nil, errImageBroken
		}
		l := int(binary.BigEndian.Uint16(b[pos:]))
		if l < 2 || pos+l > len(b) {
			return nil, errImageBroken
		}
		seg := b[pos-2 : pos+l] // FF m len data
		data := b[pos+2 : pos+l]
		pos += l
		switch {
		case m == 0xE0: // APP0 (JFIF)。縮小画像の入っていない最小の形だけ残す。
			if jfif == nil && l == 16 && bytes.HasPrefix(data, []byte("JFIF\x00")) {
				jfif = seg
			}
		case m == 0xE1: // APP1 (EXIF・XMP)。向きだけ拾って、本体は捨てる。
			if bytes.HasPrefix(data, []byte("Exif\x00\x00")) && orientation == 0 {
				orientation = exifOrientation(data[6:])
			}
		case m == 0xE2: // APP2。色の設定（ICC）だけ残す。
			if bytes.HasPrefix(data, []byte("ICC_PROFILE\x00")) && iccTotal+len(seg) <= maxICCBytes {
				iccTotal += len(seg)
				body = append(body, seg...)
			}
		case m == 0xEE: // APP14 (Adobe)。CMYK の色の解釈に要る小さな欄。
			if l <= 16 && bytes.HasPrefix(data, []byte("Adobe")) {
				body = append(body, seg...)
			}
		case m >= 0xE3 && m <= 0xEF, m == 0xFE: // その他の APP とコメント
		case m == 0xDA: // SOS。続くエントロピー符号を次の印まで写す。
			body = append(body, seg...)
			start := pos
			for {
				if pos+1 >= len(b) {
					return nil, errImageBroken
				}
				if b[pos] == 0xFF && b[pos+1] != 0x00 && !(b[pos+1] >= 0xD0 && b[pos+1] <= 0xD7) {
					break
				}
				pos++
			}
			body = append(body, b[start:pos]...)
		case m >= 0xC0 && m <= 0xCF, m == 0xDB, m == 0xDD, m == 0xDC, m == 0xDE, m == 0xDF:
			// SOF・DHT・DAC・DQT・DRI・DNL・DHP・EXP
			body = append(body, seg...)
		default:
			// 予約・拡張（JPEG-LS / XT など）。ブラウザーも表示しない。
			return nil, errImageBroken
		}
	}
}

// exifOrientation は TIFF 形式の EXIF から向き（タグ 0x0112）を読む。無ければ 0。
func exifOrientation(tiff []byte) uint16 {
	if len(tiff) < 8 {
		return 0
	}
	var bo binary.ByteOrder
	switch string(tiff[:4]) {
	case "II*\x00":
		bo = binary.LittleEndian
	case "MM\x00*":
		bo = binary.BigEndian
	default:
		return 0
	}
	ifd := int(bo.Uint32(tiff[4:]))
	if ifd < 8 || ifd+2 > len(tiff) {
		return 0
	}
	n := int(bo.Uint16(tiff[ifd:]))
	for i := range n {
		e := ifd + 2 + 12*i
		if e+12 > len(tiff) {
			return 0
		}
		if bo.Uint16(tiff[e:]) == 0x0112 && bo.Uint16(tiff[e+2:]) == 3 {
			return bo.Uint16(tiff[e+8:])
		}
	}
	return 0
}

// exifOrientationSegment は向きだけを持つ最小の APP1 を作る。
func exifOrientationSegment(o uint16) []byte {
	tiff := []byte{
		'M', 'M', 0, 42, 0, 0, 0, 8, // ビッグエンディアン、IFD0 は 8 バイト目
		0, 1, // 項目1つ
		0x01, 0x12, 0, 3, 0, 0, 0, 1, byte(o >> 8), byte(o), 0, 0, // Orientation, SHORT, 1個
		0, 0, 0, 0, // 次の IFD は無し
	}
	data := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(data)+2))
	return append(seg, data...)
}

// --- PNG -------------------------------------------------------------------

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// pngKeep は残すチャンク。表示に要るもの（色・透明・アニメーション）だけ。
// テキスト（tEXt・zTXt・iTXt）・EXIF（eXIf）・時刻・未知のものは捨てる。
var pngKeep = map[string]bool{
	"IHDR": true, "PLTE": true, "IDAT": true, "IEND": true,
	"tRNS": true, "gAMA": true, "cHRM": true, "sRGB": true, "iCCP": true, "sBIT": true,
	"pHYs": true, "bKGD": true, "acTL": true, "fcTL": true, "fdAT": true,
}

func sanitizePNG(b []byte) ([]byte, error) {
	if !bytes.HasPrefix(b, pngSignature) {
		return nil, errImageBroken
	}
	out := make([]byte, 0, len(b))
	out = append(out, pngSignature...)
	var ihdr, idat []byte
	animated := false
	iccTotal := 0
	for pos := len(pngSignature); ; {
		if pos+12 > len(b) {
			return nil, errImageBroken // IEND が無い
		}
		n := int(binary.BigEndian.Uint32(b[pos:]))
		if n < 0 || n > len(b)-pos-12 {
			return nil, errImageBroken
		}
		typ := string(b[pos+4 : pos+8])
		chunk := b[pos : pos+12+n]
		data := b[pos+8 : pos+8+n]
		pos += 12 + n
		if ihdr == nil && typ != "IHDR" {
			return nil, errImageBroken
		}
		switch typ {
		case "IHDR":
			if ihdr != nil || n != 13 {
				return nil, errImageBroken
			}
			ihdr = data
		case "IDAT":
			idat = append(idat, data...)
		case "acTL":
			animated = true
		case "iCCP":
			if iccTotal += n; iccTotal > maxICCBytes {
				continue
			}
		}
		if pngKeep[typ] {
			out = append(out, chunk...)
		}
		if typ == "IEND" {
			break // 後ろに付いているものは捨てる
		}
	}
	if len(idat) == 0 {
		return nil, errImageBroken
	}
	// アニメーション PNG は2枚目以降が別の圧縮データ（fdAT）になるので、
	// 1枚目の大きさの確かめは静止画だけにする。
	if !animated {
		if err := checkPNGDataLength(ihdr, idat); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checkPNGDataLength は IDAT の圧縮データを展開して、画像の大きさぶんちょうどで
// 終わること（後ろに何も付いていないこと・チェックサムが合うこと）を確かめる。
func checkPNGDataLength(ihdr, idat []byte) error {
	w := int64(binary.BigEndian.Uint32(ihdr[0:]))
	h := int64(binary.BigEndian.Uint32(ihdr[4:]))
	if err := checkImageSize(int(min(w, maxImageSide+1)), int(min(h, maxImageSide+1))); err != nil {
		return err
	}
	depth, colorType, interlace := int64(ihdr[8]), ihdr[9], ihdr[12]
	channels := map[byte]int64{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}[colorType]
	if channels == 0 || depth == 0 {
		return errImageBroken
	}
	bits := depth * channels
	rowBytes := func(cols int64) int64 { return 1 + (cols*bits+7)/8 }
	var want int64
	if interlace == 0 {
		want = h * rowBytes(w)
	} else {
		// Adam7 の7回ぶん。
		for _, p := range [7][4]int64{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
			cols := (w - p[0] + p[2] - 1) / p[2]
			rows := (h - p[1] + p[3] - 1) / p[3]
			if cols > 0 && rows > 0 {
				want += rows * rowBytes(cols)
			}
		}
	}
	src := bytes.NewReader(idat)
	zr, err := zlib.NewReader(src)
	if err != nil {
		return errImageBroken
	}
	got, err := io.Copy(io.Discard, io.LimitReader(zr, want+1))
	if err != nil || got != want {
		return errImageBroken
	}
	// 展開を終わりまで進めてチェックサムを確かめる（読み残しがあれば壊れている）。
	if n, err := io.Copy(io.Discard, zr); err != nil || n != 0 {
		return errImageBroken
	}
	if src.Len() != 0 {
		return errImageBroken // 圧縮データの後ろに何か付いている
	}
	return nil
}

// --- GIF -------------------------------------------------------------------

func sanitizeGIF(b []byte) ([]byte, error) {
	if len(b) < 13 || (!bytes.HasPrefix(b, []byte("GIF87a")) && !bytes.HasPrefix(b, []byte("GIF89a"))) {
		return nil, errImageBroken
	}
	pos := 13
	if b[10]&0x80 != 0 {
		pos += 3 << (int(b[10]&0x07) + 1)
	}
	if pos > len(b) {
		return nil, errImageBroken
	}
	out := make([]byte, 0, len(b))
	out = append(out, b[:pos]...)
	// subBlocks は pos から始まるサブブロックの並び（0 で終わる）の終わりを返す。
	subBlocks := func(pos int) (int, bool) {
		for {
			if pos >= len(b) {
				return 0, false
			}
			n := int(b[pos])
			pos++
			if n == 0 {
				return pos, true
			}
			pos += n
		}
	}
	for {
		if pos >= len(b) {
			return nil, errImageBroken // 終端が無い
		}
		switch b[pos] {
		case 0x3B: // 終端。後ろに付いているものは捨てる。
			return append(out, 0x3B), nil
		case 0x2C: // 画像
			if pos+10 > len(b) {
				return nil, errImageBroken
			}
			end := pos + 10
			if b[pos+9]&0x80 != 0 {
				end += 3 << (int(b[pos+9]&0x07) + 1)
			}
			end++ // LZW の最小符号長
			end, ok := subBlocks(end)
			if !ok {
				return nil, errImageBroken
			}
			out = append(out, b[pos:end]...)
			pos = end
		case 0x21: // 拡張
			if pos+2 > len(b) {
				return nil, errImageBroken
			}
			label := b[pos+1]
			end, ok := subBlocks(pos + 2)
			if !ok {
				return nil, errImageBroken
			}
			keep := label == 0xF9 // 表示の制御（遅延・透明）
			if label == 0xFF && pos+14 <= len(b) && b[pos+2] == 11 {
				app := string(b[pos+3 : pos+14])
				keep = app == "NETSCAPE2.0" || app == "ANIMEXTS1.0" // 繰り返しの回数
			}
			if keep {
				out = append(out, b[pos:end]...)
			}
			pos = end
		default:
			return nil, errImageBroken
		}
	}
}

// --- WebP ------------------------------------------------------------------

// webpKeep は残すチャンク。EXIF・XMP・未知のものは捨てる。
var webpKeep = map[string]bool{"VP8 ": true, "VP8L": true, "VP8X": true, "ALPH": true, "ANIM": true, "ANMF": true, "ICCP": true}

func sanitizeWebP(b []byte) ([]byte, error) {
	if len(b) < 20 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return nil, errImageBroken
	}
	riffEnd := 8 + int64(binary.LittleEndian.Uint32(b[4:]))
	if riffEnd > int64(len(b)) || riffEnd < 12 {
		return nil, errImageBroken
	}
	out := make([]byte, 12, len(b))
	copy(out, b[:12])
	iccTotal := 0
	sawImage := false
	for pos := int64(12); pos < riffEnd; {
		if pos+8 > riffEnd {
			return nil, errImageBroken
		}
		fourcc := string(b[pos : pos+4])
		n := int64(binary.LittleEndian.Uint32(b[pos+4:]))
		end := pos + 8 + n + n%2
		if pos+8+n > riffEnd {
			return nil, errImageBroken
		}
		end = min(end, riffEnd)
		chunk := b[pos:end]
		pos = end
		if fourcc == "ICCP" {
			if iccTotal += int(n); iccTotal > maxICCBytes {
				continue
			}
		}
		if !webpKeep[fourcc] {
			continue
		}
		start := len(out)
		out = append(out, chunk...)
		if len(chunk)%2 == 1 {
			out = append(out, 0)
		}
		switch fourcc {
		case "VP8X":
			if n < 10 {
				return nil, errImageBroken
			}
			out[start+8] &^= 0x08 | 0x04 // EXIF・XMP を持つ印を下ろす
		case "VP8 ", "VP8L", "ANMF":
			sawImage = true
		}
	}
	if !sawImage {
		return nil, errImageBroken
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out, nil
}

// checkWebPSize は WebP の縦横を読んで上限を確かめる（標準ライブラリに WebP の
// 読み込みが無いので、ここで見出しを読む）。
func checkWebPSize(b []byte) error {
	for pos := 12; pos+8 <= len(b); {
		fourcc := string(b[pos : pos+4])
		n := int(binary.LittleEndian.Uint32(b[pos+4:]))
		data := b[pos+8 : min(pos+8+n, len(b))]
		switch fourcc {
		case "VP8X":
			if len(data) < 10 {
				return errImageBroken
			}
			w := 1 + (int(data[4]) | int(data[5])<<8 | int(data[6])<<16)
			h := 1 + (int(data[7]) | int(data[8])<<8 | int(data[9])<<16)
			return checkImageSize(w, h)
		case "VP8L":
			if len(data) < 5 || data[0] != 0x2F {
				return errImageBroken
			}
			v := binary.LittleEndian.Uint32(data[1:])
			return checkImageSize(int(v&0x3FFF)+1, int(v>>14&0x3FFF)+1)
		case "VP8 ":
			if len(data) < 10 || data[3] != 0x9D || data[4] != 0x01 || data[5] != 0x2A {
				return errImageBroken
			}
			return checkImageSize(int(binary.LittleEndian.Uint16(data[6:])&0x3FFF), int(binary.LittleEndian.Uint16(data[8:])&0x3FFF))
		}
		pos += 8 + n + n%2
	}
	return errImageBroken
}
