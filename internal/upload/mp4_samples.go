package upload

// サンプルの中身の検査。
//
// # 何を防ぎたいか
//
// 表（moov）が正しく、未参照の領域も無い動画でも、サンプルそのものに任意のデータを
// 入れれば運べる。H.264 には「何を入れてもよい」入れ物がいくつかあり（SEI の
// user_data_unregistered、filler data、未定義の NAL 型）、AAC にも同じく
// データ用の要素がある。そこへ ZIP などを入れて投稿されると、動画の置き場が
// 任意のファイルの配布場所になる。
//
// # どこまで防げるか
//
// デコードはしない（1 vCPU のサーバーで投稿のたびに数秒ぶんの CPU を使わないため。
// パッケージ冒頭の mp4.go のコメント参照）。そのため、スライス（映像の本体）の
// 中身に巧妙に埋め込まれたデータは見分けられない。ここで落とせるのは次のもの。
//
//   - 何を入れてもよい入れ物を使ったもの: 未定義・拡張用の NAL 型、大きな SEI、
//     0xFF 以外を含む filler data
//   - そのまま貼り込んだもの: H.264 の NAL の中には 00 00 00〜00 00 02 の並びが
//     現れない（エンコーダーが必ず 03 を挟む）。ZIP や画像などをそのまま入れると、
//     ほぼ確実にこの並びが現れる
//   - 映像のふりをしただけのもの: スライスの先頭（何番目のマクロブロックから・
//     スライスの種類・どの PPS を使うか）が映像の大きさや設定と噛み合わない
//   - 音声で運ぶもの: AAC の1フレームは規格上 1チャンネル 768 バイトまで。
//     それを超えるフレームや、ビットレートが音声としてあり得ないものは断る
//
// 残るのは「スライスの先頭を正しく書き、中身を 00 00 0x が出ないよう加工して
// 埋め込む」もの。取り出すには専用の道具が要り、見た目は壊れた動画になる。
// ここは通報・管理者による削除・再生用URLの短い寿命で受ける。

const (
	// maxSEINALBytes / maxSEITotalBytes は SEI の大きさの上限。x264 は最初のフレームに
	// 設定を書いた 1KB 弱の SEI を入れ、ハードウェアのエンコーダーは各フレームに
	// 数十バイトの SEI を付けることがある。それより十分大きく、データを運ぶには小さい値。
	maxSEINALBytes   = 4 * 1024
	maxSEITotalBytes = 64 * 1024
	// maxParamSetBytes はサンプルの中に置かれた SPS・PPS の大きさの上限（avc3）。
	// 実際は数十バイト。
	maxParamSetBytes = 512
	// aacMaxFrameBytesPerChannel は AAC の1フレームの上限（規格上 6144 ビット/チャンネル）。
	aacMaxFrameBytesPerChannel = 6144 / 8
	// audioMaxBitsPerSecond は音声のビットレートの上限。端末の書き出しは 128kbps。
	audioMaxBitsPerSecond = 384_000
	// audioMaxChannels は音声のチャンネル数の上限。端末はステレオまでにして書き出す。
	audioMaxChannels = 2
)

var errVideoSamples = errVideo("動画の映像・音声のデータに不正な内容が含まれています")

// H.264 の NAL の型（ITU-T H.264 表 7-1）。
const (
	nalSliceNonIDR = 1
	nalSliceIDR    = 5
	nalSEI         = 6
	nalSPS         = 7
	nalPPS         = 8
	nalAUD         = 9
	nalEndSeq      = 10
	nalEndStream   = 11
	nalFiller      = 12
)

// checkVideoSamples は映像トラックの各サンプルを NAL に分けて確かめる。
func checkVideoSamples(body []byte, t *trackInfo) error {
	if t == nil || t.nalLengthSize == 0 {
		return errVideoBroken
	}
	mbs := uint32(((t.width + 15) / 16) * ((t.height + 15) / 16))
	ppsIDs := make(map[uint32]bool, len(t.ppsIDs))
	for id := range t.ppsIDs {
		ppsIDs[id] = true
	}
	seiTotal := 0
	for i, s := range t.samples {
		if s.end > int64(len(body)) {
			return errVideoBroken
		}
		data := body[s.start:s.end]
		hasSlice, hasIDR := false, false
		for off := 0; off < len(data); {
			if len(data)-off < t.nalLengthSize {
				return errVideoSamples
			}
			n := 0
			for _, b := range data[off : off+t.nalLengthSize] {
				n = n<<8 | int(b)
			}
			off += t.nalLengthSize
			if n == 0 || n > len(data)-off {
				return errVideoSamples
			}
			nal := data[off : off+n]
			off += n

			if nal[0]&0x80 != 0 { // forbidden_zero_bit
				return errVideoSamples
			}
			if hasStartCodeEmulation(nal[1:]) {
				return errVideoSamples
			}
			switch nal[0] & 0x1f {
			case nalSliceNonIDR, nalSliceIDR:
				if !sliceHeaderPlausible(nal, mbs, ppsIDs) {
					return errVideoSamples
				}
				hasSlice = true
				if nal[0]&0x1f == nalSliceIDR {
					hasIDR = true
				}
			case nalSEI:
				seiTotal += n
				if n > maxSEINALBytes || seiTotal > maxSEITotalBytes {
					return errVideoSamples
				}
			case nalSPS:
				if n > maxParamSetBytes {
					return errVideoSamples
				}
			case nalPPS:
				if n > maxParamSetBytes {
					return errVideoSamples
				}
				id, ok := ppsID(nal)
				if !ok {
					return errVideoSamples
				}
				ppsIDs[id] = true
			case nalAUD:
				if n > 2 {
					return errVideoSamples
				}
			case nalEndSeq, nalEndStream:
				if n != 1 {
					return errVideoSamples
				}
			case nalFiller:
				if !isFillerPayload(nal[1:]) {
					return errVideoSamples
				}
			default:
				// データ分割（2〜4）・拡張（14, 20 など）・予約・未定義（24〜31）。
				// 端末の書き出しも一般のエンコーダーも出さず、中身を何でも入れられる。
				return errVideoSamples
			}
		}
		if !hasSlice {
			return errVideoSamples
		}
		// 最初のフレームは IDR でないとデコードを始められない（正しい書き出しは必ずそうなる）。
		if i == 0 && !hasIDR {
			return errVideoSamples
		}
	}
	return nil
}

// checkAudioSamples は音声トラックの各サンプル（AAC の1フレーム）の大きさと、
// 全体のビットレートを確かめる。
func checkAudioSamples(body []byte, t *trackInfo) error {
	if t.channels < 1 || t.channels > audioMaxChannels {
		return errVideoSamples
	}
	maxFrame := int64(aacMaxFrameBytesPerChannel * t.channels)
	var total int64
	for _, s := range t.samples {
		if s.end > int64(len(body)) {
			return errVideoBroken
		}
		size := s.end - s.start
		if size > maxFrame {
			return errVideoSamples
		}
		total += size
	}
	// 長さが極端に短く名乗られていても割り算で水増しされないよう、1秒未満は1秒として測る。
	durMs := max(toMs(t.mediaDuration, t.mediaTimescale), 1000)
	if total*8*1000/durMs > audioMaxBitsPerSecond {
		return errVideoSamples
	}
	return nil
}

// hasStartCodeEmulation は b に 00 00 00 / 00 00 01 / 00 00 02 の並びがあるかを返す。
// H.264 の NAL の中にはこの並びは現れない（規格 7.4.1）。
func hasStartCodeEmulation(b []byte) bool {
	for i := 0; i+2 < len(b); i++ {
		if b[i+1] != 0 {
			// b[i+1] が 0 でなければ、i と i+1 から始まる並びはどちらも当たらない。
			i++
			continue
		}
		if b[i] == 0 && b[i+2] <= 2 {
			return true
		}
	}
	return false
}

// isFillerPayload は filler data の中身（NAL の見出しの後ろ）が 0xFF の並びと
// 終わりの 0x80 だけでできているかを返す。
func isFillerPayload(b []byte) bool {
	if len(b) == 0 || b[len(b)-1] != 0x80 {
		return false
	}
	for _, c := range b[:len(b)-1] {
		if c != 0xFF {
			return false
		}
	}
	return true
}

// sliceHeaderPlausible はスライスの先頭3つの欄が映像と噛み合うかを見る。
//
//   - first_mb_in_slice: 画面のマクロブロック数より小さい
//   - slice_type: 0〜9
//   - pic_parameter_set_id: 既に出てきた PPS のどれか
func sliceHeaderPlausible(nal []byte, mbs uint32, ppsIDs map[uint32]bool) bool {
	br := newBitReader(rbspPrefix(nal[1:], 32))
	firstMB, ok1 := br.ue()
	sliceType, ok2 := br.ue()
	pps, ok3 := br.ue()
	if !ok1 || !ok2 || !ok3 {
		return false
	}
	return firstMB < mbs && sliceType <= 9 && ppsIDs[pps]
}

// ppsID は PPS の NAL から pic_parameter_set_id を読む（0〜255）。
func ppsID(nal []byte) (uint32, bool) {
	if len(nal) < 2 {
		return 0, false
	}
	br := newBitReader(rbspPrefix(nal[1:], 16))
	id, ok := br.ue()
	return id, ok && id <= 255
}

// rbspPrefix は NAL の中身の先頭 max バイトぶんから、エミュレーション防止の 03 を
// 取り除いたものを返す（見出しの欄を読むだけなので先頭しか要らない）。
func rbspPrefix(b []byte, max int) []byte {
	out := make([]byte, 0, max)
	zeros := 0
	for _, c := range b {
		if len(out) >= max {
			break
		}
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

// bitReader は Exp-Golomb（ue(v)）を読むためだけの最小のビット読み。
type bitReader struct {
	b   []byte
	pos int // ビット位置
}

func newBitReader(b []byte) *bitReader { return &bitReader{b: b} }

func (r *bitReader) bit() (uint32, bool) {
	if r.pos >= len(r.b)*8 {
		return 0, false
	}
	v := uint32(r.b[r.pos/8]>>(7-r.pos%8)) & 1
	r.pos++
	return v, true
}

// ue は符号なし Exp-Golomb を読む。32ビットに収まらないものは読めない扱いにする。
func (r *bitReader) ue() (uint32, bool) {
	zeros := 0
	for {
		b, ok := r.bit()
		if !ok {
			return 0, false
		}
		if b == 1 {
			break
		}
		zeros++
		if zeros > 31 {
			return 0, false
		}
	}
	var v uint32
	for range zeros {
		b, ok := r.bit()
		if !ok {
			return 0, false
		}
		v = v<<1 | b
	}
	return (1<<zeros - 1) + v, true
}
