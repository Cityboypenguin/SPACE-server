package upload

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// テスト用の動画は scripts/gen_video_fixtures.sh で作る。

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "video", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

func inspect(b []byte) (VideoInfo, error) {
	head := b
	if len(head) > videoHeadLimit {
		head = head[:videoHeadLimit]
	}
	return InspectMP4(head, int64(len(b)))
}

func TestInspectMP4_Accepts(t *testing.T) {
	cases := []struct {
		name          string
		width, height int
		audio         bool
	}{
		{"landscape.mp4", 320, 180, true},
		{"portrait.mp4", 180, 320, true},
		{"noaudio.mp4", 320, 180, false},
		{"hd720.mp4", 1280, 720, false},
		{"hd720_portrait.mp4", 720, 1280, false},
		{"d60.mp4", 64, 36, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			info, err := inspect(fixture(t, c.name))
			if err != nil {
				t.Fatalf("InspectMP4: %v", err)
			}
			if info.Width != c.width || info.Height != c.height {
				t.Errorf("size = %dx%d, want %dx%d", info.Width, info.Height, c.width, c.height)
			}
			if info.HasAudio != c.audio {
				t.Errorf("HasAudio = %v, want %v", info.HasAudio, c.audio)
			}
			if info.FPSMilli <= 0 || info.FPSMilli > videoMaxFPSMilli {
				t.Errorf("FPSMilli = %d", info.FPSMilli)
			}
		})
	}
}

// 60秒ちょうどの動画は、音声の先頭の無音で少し伸びても通る。
func TestInspectMP4_SixtySecondsExactlyIsAccepted(t *testing.T) {
	info, err := inspect(fixture(t, "d60.mp4"))
	if err != nil {
		t.Fatalf("InspectMP4: %v", err)
	}
	if info.DurationMs < 60_000 || info.DurationMs > videoMaxDurationMs {
		t.Errorf("DurationMs = %d, want 60000..%d", info.DurationMs, videoMaxDurationMs)
	}
}

func TestInspectMP4_Rejects(t *testing.T) {
	cases := []struct {
		name string
		want error
	}{
		{"d61.mp4", errVideoTooLong},
		{"fhd1080.mp4", errVideoTooLarge},
		{"fps60.mp4", errVideoFPS},
		{"hevc.mp4", errVideoCodec},
		{"mp3audio.mp4", errVideoAudioCodec},
		{"notfaststart.mp4", errVideoNotFast},
		{"fragmented.mp4", errVideoNotFast},
		{"quicktime.mov", errVideoNotMP4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := inspect(fixture(t, c.name))
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if !IsVideoRejection(err) {
				t.Errorf("IsVideoRejection(%v) = false", err)
			}
		})
	}
}

// 中身が画像や HTML のファイル（拡張子や Content-Type だけ mp4 を名乗る）は落ちる。
func TestInspectMP4_RejectsNonVideoBytes(t *testing.T) {
	for _, b := range [][]byte{
		[]byte("<!doctype html><script>alert(1)</script>"),
		{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0},
		{},
	} {
		if _, err := InspectMP4(b, int64(max(len(b), 1))); err == nil {
			t.Errorf("InspectMP4(%q) succeeded", b)
		}
	}
}

func TestInspectMP4_RejectsCorruption(t *testing.T) {
	good := fixture(t, "landscape.mp4")

	t.Run("truncated", func(t *testing.T) {
		b := good[:len(good)-100]
		if _, err := inspect(b); err == nil {
			t.Fatal("truncated file was accepted")
		}
	})
	t.Run("trailing garbage", func(t *testing.T) {
		b := append(bytes.Clone(good), []byte("garbage!")...)
		if _, err := inspect(b); err == nil {
			t.Fatal("file with trailing bytes was accepted")
		}
	})
	t.Run("chunk offset outside mdat", func(t *testing.T) {
		b := bytes.Clone(good)
		i := bytes.Index(b, []byte("stco"))
		if i < 0 {
			t.Fatal("no stco in fixture")
		}
		// version/flags(4) と entry_count(4) の後ろの最初のオフセットを壊す。
		binary.BigEndian.PutUint32(b[i+4+8:], uint32(len(b)+1000))
		if _, err := inspect(b); err == nil {
			t.Fatal("file with out-of-range chunk offset was accepted")
		}
	})
	t.Run("sample count mismatch", func(t *testing.T) {
		b := bytes.Clone(good)
		i := bytes.Index(b, []byte("stsz"))
		if i < 0 {
			t.Fatal("no stsz in fixture")
		}
		// sample_size が 0 のとき sample_count は version/flags(4)+sample_size(4) の後ろ。
		count := binary.BigEndian.Uint32(b[i+4+8:])
		binary.BigEndian.PutUint32(b[i+4+8:], count-1)
		if _, err := inspect(b); err == nil {
			t.Fatal("file with mismatching sample tables was accepted")
		}
	})
	t.Run("box size beyond parent", func(t *testing.T) {
		b := bytes.Clone(good)
		i := bytes.Index(b, []byte("mvhd"))
		binary.BigEndian.PutUint32(b[i-4:], 0x7fffffff)
		if _, err := inspect(b); err == nil {
			t.Fatal("file with oversized box was accepted")
		}
	})
	t.Run("missing avcC", func(t *testing.T) {
		b := bytes.Clone(good)
		i := bytes.Index(b, []byte("avcC"))
		copy(b[i:], "xxxx")
		if _, err := inspect(b); err == nil {
			t.Fatal("file without avcC was accepted")
		}
	})
	t.Run("moov beyond head", func(t *testing.T) {
		// 先頭に読んだ範囲に moov が収まっていない場合。
		_, err := InspectMP4(good[:64], int64(len(good)))
		if !errors.Is(err, errVideoNotFast) {
			t.Fatalf("err = %v, want errVideoNotFast", err)
		}
	})
}

// 表の水増しで検査の CPU とメモリを食わせられないこと。
func TestInspectMP4_RejectsInflatedTables(t *testing.T) {
	b := bytes.Clone(fixture(t, "landscape.mp4"))
	i := bytes.Index(b, []byte("stts"))
	binary.BigEndian.PutUint32(b[i+4+4:], 0x7fffffff) // entry_count
	if _, err := inspect(b); err == nil {
		t.Fatal("inflated stts was accepted")
	}
}

// PadMP4 は動画を全体 size バイトに膨らませる（大きさの境界のテスト用）。
// 足すのは映像の最後のサンプルに付けた filler data（0xFF の並び）で、表も合わせて
// 書き換えるので、構造としても中身の検査としても正しいまま。
func padMP4(t *testing.T, b []byte, size int) []byte {
	t.Helper()
	grow := size - len(b)
	if grow == 0 {
		return bytes.Clone(b)
	}
	tracks := tracksOf(t, b)
	ls := tracks.video.nalLengthSize
	if grow < ls+2 {
		t.Fatalf("grow %d is too small for a filler NAL", grow)
	}
	nal := make([]byte, grow)
	n := grow - ls
	for i := range ls {
		nal[ls-1-i] = byte(n >> (8 * i))
	}
	nal[ls] = nalFiller
	for i := ls + 1; i < grow-1; i++ {
		nal[i] = 0xFF
	}
	nal[grow-1] = 0x80
	return insertIntoLastSample(t, b, "vide", nal)
}

// tracksOf は b を検査してトラックを返す（テストの組み立て用）。
func tracksOf(t *testing.T, b []byte) mp4Tracks {
	t.Helper()
	head := b
	if len(head) > videoHeadLimit {
		head = head[:videoHeadLimit]
	}
	_, tracks, err := inspectMP4(head, int64(len(b)))
	if err != nil {
		t.Fatalf("inspectMP4: %v", err)
	}
	return tracks
}

// insertIntoLastSample は handler（"vide" / "soun"）のトラックの最後のサンプルの後ろに
// extra を差し込み、そのサンプルの大きさ（stsz）・後ろにあるチャンクの位置（stco）・
// mdat の大きさを合わせて書き換える。
func insertIntoLastSample(t *testing.T, b []byte, handler string, extra []byte) []byte {
	t.Helper()
	tracks := tracksOf(t, b)
	tr := tracks.video
	if handler == "soun" {
		tr = tracks.audio
	}
	if tr == nil || len(tr.samples) == 0 {
		t.Fatalf("no %s track", handler)
	}
	at := tr.samples[len(tr.samples)-1].end
	grow := uint32(len(extra))

	out := bytes.Clone(b)
	top, err := children(out)
	if err != nil {
		t.Fatalf("children: %v", err)
	}
	moov, err := children(top["moov"][0])
	if err != nil {
		t.Fatalf("moov: %v", err)
	}
	for _, trak := range moov["trak"] {
		mdia := descend(t, trak, "mdia")
		hdlr := mdia["hdlr"][0]
		stbl := descend(t, trak, "mdia", "minf", "stbl")
		if string(hdlr[8:12]) == handler {
			stsz := stbl["stsz"][0]
			if binary.BigEndian.Uint32(stsz[4:]) != 0 {
				t.Fatal("stsz uses a fixed sample size")
			}
			count := int(binary.BigEndian.Uint32(stsz[8:]))
			last := 12 + 4*(count-1)
			binary.BigEndian.PutUint32(stsz[last:], binary.BigEndian.Uint32(stsz[last:])+grow)
		}
		stco := stbl["stco"][0]
		for i := range int(binary.BigEndian.Uint32(stco[4:])) {
			p := stco[8+4*i:]
			if off := binary.BigEndian.Uint32(p); int64(off) >= at {
				binary.BigEndian.PutUint32(p, off+grow)
			}
		}
	}
	i := bytes.Index(out, []byte("mdat"))
	start := i - 4
	binary.BigEndian.PutUint32(out[start:], binary.BigEndian.Uint32(out[start:])+grow)

	res := make([]byte, 0, len(out)+len(extra))
	res = append(res, out[:at]...)
	res = append(res, extra...)
	res = append(res, out[at:]...)
	return res
}

func descend(t *testing.T, b []byte, path ...string) map[string][][]byte {
	t.Helper()
	m, err := children(b)
	if err != nil {
		t.Fatalf("children: %v", err)
	}
	for _, typ := range path {
		if m, err = children(m[typ][0]); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
	}
	return m
}

// lengthPrefixed は NAL に4バイトの長さを付ける（テスト用の動画はどれも4バイト）。
func lengthPrefixed(t *testing.T, b []byte, nal []byte) []byte {
	t.Helper()
	if ls := tracksOf(t, b).video.nalLengthSize; ls != 4 {
		t.Fatalf("nal length size = %d", ls)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(len(nal)))
	return append(out, nal...)
}

func TestInspectMP4Full_AcceptsPaddedWithFiller(t *testing.T) {
	b := padMP4(t, fixture(t, "landscape.mp4"), 3_000_000)
	if _, err := InspectMP4Full(b); err != nil {
		t.Fatalf("InspectMP4Full: %v", err)
	}
}

// サンプルの中に埋め込んだデータは、入れ物の種類ごとに落ちる。
func TestInspectMP4Full_RejectsDataHiddenInSamples(t *testing.T) {
	base := fixture(t, "landscape.mp4")
	noZeros := bytes.Repeat([]byte("hidden-archive-"), 600) // 約9KB、00 を含まない
	zipLike := append([]byte("PK\x03\x04\x14\x00\x00\x00\x08\x00"), bytes.Repeat([]byte{0x00, 0x00, 0x01, 0x42}, 100)...)
	cases := []struct {
		name  string
		build func() []byte
	}{
		{"big SEI", func() []byte {
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, append([]byte{nalSEI}, noZeros...)))
		}},
		{"undefined NAL type 31", func() []byte {
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, append([]byte{31}, "secret"...)))
		}},
		{"SVC extension NAL type 14", func() []byte {
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, append([]byte{14}, "secret"...)))
		}},
		{"filler with data", func() []byte {
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, append([]byte{nalFiller}, "secret\x80"...)))
		}},
		{"raw bytes pasted into a slice", func() []byte {
			// 先頭は映像として通る形（first_mb=0, slice_type=7, pps=0）にして、中身に生のデータ。
			nal := append([]byte{0x21, 0x88, 0xC0}, zipLike...)
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, nal))
		}},
		{"slice starting past the last macroblock", func() []byte {
			// first_mb_in_slice = 254（320×180 は 20×12 = 240 マクロブロック）。
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, []byte{0x21, 0x01, 0xFF, 0xFF, 0x80}))
		}},
		{"truncated NAL length", func() []byte {
			return insertIntoLastSample(t, base, "vide", []byte{0x00, 0x00, 0x10, 0x00, 0x21})
		}},
		{"slice pointing at a PPS that was never sent", func() []byte {
			// first_mb=0, slice_type=7, pps_id=5（avcC にあるのは 0 だけ）。
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, []byte{0x21, 0x88, 0x34}))
		}},
		{"slice type out of range", func() []byte {
			// first_mb=0, slice_type=12, pps_id=0。
			return insertIntoLastSample(t, base, "vide", lengthPrefixed(t, base, []byte{0x21, 0x8D, 0x80}))
		}},
		{"first frame is not a key frame", func() []byte {
			return withoutIDRInFirstSample(t, base)
		}},
		{"oversized AAC frame", func() []byte {
			return insertIntoLastSample(t, base, "soun", noZeros[:2000])
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := c.build()
			if _, err := inspect(b); err != nil {
				t.Fatalf("structure check should pass (to prove the sample check is what rejects it): %v", err)
			}
			_, err := InspectMP4Full(b)
			if !errors.Is(err, errVideoSamples) {
				t.Fatalf("err = %v, want errVideoSamples", err)
			}
		})
	}
}

// withoutIDRInFirstSample は最初のサンプルの IDR スライスを、大きさを変えずに
// 非 IDR スライスと名乗らせる（キーフレームから始まらない動画）。
func withoutIDRInFirstSample(t *testing.T, b []byte) []byte {
	t.Helper()
	tr := tracksOf(t, b).video
	if tr.ppsIDs[5] {
		t.Fatal("fixture unexpectedly has PPS 5")
	}
	out := bytes.Clone(b)
	s := tr.samples[0]
	changed := false
	for pos := s.start; pos+4 < s.end; {
		n := int64(binary.BigEndian.Uint32(out[pos:]))
		if out[pos+4]&0x1f == nalSliceIDR {
			out[pos+4] = out[pos+4]&^0x1f | nalSliceNonIDR
			changed = true
		}
		pos += 4 + n
	}
	if !changed {
		t.Fatal("first sample has no IDR slice")
	}
	return out
}

// 音声の大きさの検査は、トラックの情報だけで確かめる。
func TestCheckAudioSamples(t *testing.T) {
	frames := func(n int, size int64) []span {
		out := make([]span, n)
		for i := range out {
			out[i] = span{int64(i) * size, int64(i+1) * size}
		}
		return out
	}
	body := make([]byte, 200_000)
	cases := []struct {
		name string
		tr   trackInfo
		ok   bool
	}{
		// 1秒に 40×1000 バイト = 320kbps（上限 384kbps 以内）。
		{"normal bitrate", trackInfo{channels: 2, mediaTimescale: 1000, mediaDuration: 1000, samples: frames(40, 1000)}, true},
		// 1秒に 100×1000 バイト = 800kbps。1フレームは上限内でも、全体で多すぎる。
		{"bitrate too high", trackInfo{channels: 2, mediaTimescale: 1000, mediaDuration: 1000, samples: frames(100, 1000)}, false},
		// 長さを 10ms と名乗っても1秒として測るので、320kbps 相当は通る（割り算で水増しされない）。
		{"tiny declared duration is measured as one second", trackInfo{channels: 2, mediaTimescale: 1000, mediaDuration: 10, samples: frames(40, 1000)}, true},
		{"frame over the per-channel limit", trackInfo{channels: 1, mediaTimescale: 1000, mediaDuration: 1000, samples: frames(1, 769)}, false},
		{"three channels", trackInfo{channels: 3, mediaTimescale: 1000, mediaDuration: 1000, samples: frames(1, 100)}, false},
		{"no channels", trackInfo{channels: 0, mediaTimescale: 1000, mediaDuration: 1000, samples: frames(1, 100)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkAudioSamples(body, &c.tr)
			if c.ok && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if !c.ok && !errors.Is(err, errVideoSamples) {
				t.Fatalf("err = %v, want errVideoSamples", err)
			}
		})
	}
}

func TestHasStartCodeEmulation(t *testing.T) {
	cases := map[string]struct {
		b    []byte
		want bool
	}{
		"plain":              {[]byte{1, 2, 3, 4}, false},
		"escaped":            {[]byte{0, 0, 3, 0, 0, 3, 1}, false},
		"start code":         {[]byte{9, 0, 0, 1, 9}, true},
		"three zeros":        {[]byte{0, 0, 0}, true},
		"00 00 02":           {[]byte{7, 0, 0, 2}, true},
		"zeros split by one": {[]byte{0, 1, 0, 1, 0}, false},
	}
	for name, c := range cases {
		if got := hasStartCodeEmulation(c.b); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestBitReaderUE(t *testing.T) {
	// 1 | 010 | 011 | 00100 | 0001000 → 0, 1, 2, 3, 7
	br := newBitReader([]byte{0b10100110, 0b01000001, 0b00000000})
	for _, want := range []uint32{0, 1, 2, 3, 7} {
		got, ok := br.ue()
		if !ok || got != want {
			t.Fatalf("ue = %d, %v; want %d", got, ok, want)
		}
	}
}

// mdat の中に、どのサンプルも指していない大きな領域があるものは落ちる
// （1秒の動画に ZIP を抱き合わせて、動画の置き場を任意のファイルの配布に使う手口）。
func TestInspectMP4_RejectsHiddenDataInMdat(t *testing.T) {
	b := fixture(t, "landscape.mp4")
	i := bytes.Index(b, []byte("mdat"))
	start := i - 4
	hidden := bytes.Repeat([]byte("PK\x03\x04hidden-archive"), 20_000) // 約400KB
	out := make([]byte, 0, len(b)+len(hidden))
	out = append(out, b...)
	out = append(out, hidden...)
	binary.BigEndian.PutUint32(out[start:], uint32(len(out)-start))
	if _, err := inspect(out); !errors.Is(err, errVideoHiddenData) {
		t.Fatalf("err = %v, want errVideoHiddenData", err)
	}
}

// 未参照の領域は、上限ちょうどまでは通り、1バイト超えると落ちる。
func TestInspectMP4_OverheadBoundary(t *testing.T) {
	b := fixture(t, "landscape.mp4")
	i := bytes.Index(b, []byte("mdat"))
	start := i - 4
	gapWith := func(n int) []byte {
		out := make([]byte, len(b)+n)
		copy(out, b)
		binary.BigEndian.PutUint32(out[start:], uint32(len(out)-start))
		return out
	}
	// 0 を足した状態で上限を探し、境界の両側を確かめる。
	lo, hi := 0, videoMaxOverheadBytes+1
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if _, err := inspect(gapWith(mid)); err == nil {
			lo = mid
		} else {
			hi = mid
		}
	}
	overhead := videoMaxOverheadBytes - lo
	if overhead <= 0 || overhead > 16*1024 {
		t.Fatalf("landscape.mp4 overhead = %d, expected a small positive value", overhead)
	}
	if _, err := inspect(gapWith(lo + 1)); !errors.Is(err, errVideoHiddenData) {
		t.Fatalf("one byte over the limit: err = %v", err)
	}
}

// 2つのトラックに同じ範囲を指させても、指している量は水増しできない。
func TestCheckOverhead_CountsUnionOfSpans(t *testing.T) {
	size := int64(videoMaxOverheadBytes) + 2000
	dup := []span{{0, 1000}, {0, 1000}, {500, 1000}}
	if err := checkOverhead(dup, size); !errors.Is(err, errVideoHiddenData) {
		t.Fatalf("duplicated spans were counted twice: err = %v", err)
	}
	if err := checkOverhead([]span{{0, 1000}, {1000, 2000}}, size); err != nil {
		t.Fatalf("adjacent spans: %v", err)
	}
}

func TestInspectMP4_ExactlyMaxBytesIsStructurallyValid(t *testing.T) {
	b := padMP4(t, fixture(t, "landscape.mp4"), int(VideoMaxBytes))
	if _, err := inspect(b); err != nil {
		t.Fatalf("InspectMP4: %v", err)
	}
}
