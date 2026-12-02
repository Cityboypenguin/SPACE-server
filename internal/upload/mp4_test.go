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

// PadMP4 は動画の mdat の後ろに 0 を足し、全体を size バイトにする（大きさの境界のテスト用）。
// mdat の大きさの欄と、mdat の最後にあるサンプルの大きさ（stsz）も書き換えるので、
// 構造としては正しく、足した分もサンプルが指している（未参照の領域にはならない）。
func padMP4(t *testing.T, b []byte, size int) []byte {
	t.Helper()
	i := bytes.Index(b, []byte("mdat"))
	if i < 4 {
		t.Fatal("no mdat")
	}
	start := i - 4
	if int(binary.BigEndian.Uint32(b[start:]))+start != len(b) {
		t.Fatal("mdat is not the last box")
	}
	grow := size - len(b)
	out := make([]byte, size)
	copy(out, b)
	// 先にサンプルを伸ばす（mdat の欄を書き換えた後だと、元の長さでは読めなくなる）。
	if grow > 0 {
		growLastSample(t, out[:len(b)], int64(len(b)), uint32(grow))
	}
	binary.BigEndian.PutUint32(out[start:], uint32(size-start))
	return out
}

// growLastSample は、ファイルの末尾 oldEnd で終わるサンプルの stsz の値を grow だけ増やす。
// children が返すのは b の部分スライスなので、書き換えはそのまま b に入る。
func growLastSample(t *testing.T, b []byte, oldEnd int64, grow uint32) {
	t.Helper()
	top, err := children(b)
	if err != nil {
		t.Fatalf("children: %v", err)
	}
	moov, err := children(top["moov"][0])
	if err != nil {
		t.Fatalf("moov: %v", err)
	}
	for _, trak := range moov["trak"] {
		stbl := descend(t, trak, "mdia", "minf", "stbl")
		sizes, err := readStsz(stbl)
		if err != nil {
			t.Fatalf("stsz: %v", err)
		}
		spans, err := checkSampleLayout(stbl, sizes, 0, oldEnd)
		if err != nil || len(spans) == 0 || spans[len(spans)-1].end != oldEnd {
			continue
		}
		stsz := stbl["stsz"][0]
		if binary.BigEndian.Uint32(stsz[4:]) != 0 {
			t.Fatal("stsz uses a fixed sample size")
		}
		last := 12 + 4*(len(sizes)-1)
		binary.BigEndian.PutUint32(stsz[last:], sizes[len(sizes)-1]+grow)
		return
	}
	t.Fatal("no sample ends at the end of mdat")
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
