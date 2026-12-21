package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/basketikun/chatgpt2api/internal/config"
	"github.com/basketikun/chatgpt2api/internal/repository"
)

func makeAnimatedGIF(t *testing.T, frames, delayUnits int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	anim := &gif.GIF{}
	for i := 0; i < frames; i++ {
		img := image.NewPaletted(image.Rect(0, 0, 4, 3), palette)
		for j := range img.Pix {
			img.Pix[j] = uint8((i + j) % 2)
		}
		anim.Image = append(anim.Image, img)
		anim.Delay = append(anim.Delay, delayUnits)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNormalizeOutputFormatGIFOnly(t *testing.T) {
	for value, want := range map[string]string{"": "", "png": "png", "GIF": "gif", " gif ": "gif"} {
		got, err := NormalizeOutputFormat(value)
		if err != nil || got != want {
			t.Fatalf("NormalizeOutputFormat(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"jpeg", "jpg", "webp", "svg", "bmp"} {
		_, err := NormalizeOutputFormat(value)
		var imageErr *ImageError
		if !errors.As(err, &imageErr) || imageErr.Param != "output_format" || imageErr.Status != 400 {
			t.Fatalf("NormalizeOutputFormat(%q) error = %v, want 400 param=output_format", value, err)
		}
	}
}

func TestParseGIFInt(t *testing.T) {
	for _, test := range []struct {
		value any
		want  int
		ok    bool
	}{
		{nil, 0, false},
		{"", 0, false},
		{float64(9), 9, true},
		{"12", 12, true},
		{int(3), 3, true},
	} {
		got, ok, err := ParseGIFInt(test.value, "frame_count", MinGIFrameCount, MaxGIFrameCount)
		if err != nil || got != test.want || ok != test.ok {
			t.Fatalf("ParseGIFInt(%#v) = %d,%v,%v", test.value, got, ok, err)
		}
	}
	for _, value := range []any{float64(1), float64(17), float64(9.5), "abc", true} {
		_, _, err := ParseGIFInt(value, "frame_count", MinGIFrameCount, MaxGIFrameCount)
		var imageErr *ImageError
		if !errors.As(err, &imageErr) || imageErr.Param != "frame_count" {
			t.Fatalf("ParseGIFInt(%#v) error = %v, want param=frame_count", value, err)
		}
	}
}

func TestValidateImageOutputRequest(t *testing.T) {
	compression := 50
	valid := []ImageRequest{
		{Model: "gpt-image-2.6", OutputFormat: "gif", FrameCount: 9, FrameDurationMs: 200},
		{Model: "gpt-image-2.6-flare", OutputFormat: "gif"},
		{Model: "gpt-image-2.6-sunburst", OutputFormat: "gif", FrameCount: 16, FrameDurationMs: 2000},
		{Model: "", OutputFormat: "gif"},
		{Model: "gpt-image-2.6", OutputFormat: "png"},
		{Model: "gpt-image-2.6"},
	}
	for _, request := range valid {
		if err := ValidateImageOutputRequest(request, 0); err != nil {
			t.Fatalf("ValidateImageOutputRequest(%+v) = %v", request, err)
		}
	}
	invalid := []struct {
		request ImageRequest
		param   string
	}{
		{ImageRequest{Model: "gpt-image-2.6", FrameCount: 9}, "frame_count"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "png", FrameDurationMs: 200}, "frame_duration_ms"},
		{ImageRequest{Model: "gpt-image-2.5", OutputFormat: "gif"}, "model"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", Stream: true}, "stream"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", Masks: [][]byte{{1}}}, "mask"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", PartialImages: 1}, "partial_images"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", OutputCompression: &compression}, "output_compression"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", FrameCount: 99}, "frame_count"},
		{ImageRequest{Model: "gpt-image-2.6", OutputFormat: "webp"}, "output_format"},
	}
	for _, test := range invalid {
		err := ValidateImageOutputRequest(test.request, 0)
		var imageErr *ImageError
		if !errors.As(err, &imageErr) || imageErr.Param != test.param || imageErr.Status != 400 || imageErr.Type != "invalid_request_error" {
			t.Fatalf("ValidateImageOutputRequest(%+v) = %v, want 400 param=%s", test.request, err, test.param)
		}
	}
}

func TestValidateImageOutputRequestConfiguredMaxFrameCount(t *testing.T) {
	request := ImageRequest{Model: "gpt-image-2.6", OutputFormat: "gif", FrameCount: 24, FrameDurationMs: 100}
	if err := ValidateImageOutputRequest(request, 0); err == nil {
		t.Fatal("frame_count=24 with default max 16 should be rejected")
	}
	if err := ValidateImageOutputRequest(request, 24); err != nil {
		t.Fatalf("frame_count=24 with configured max 24 = %v", err)
	}
	if err := ValidateImageOutputRequest(request, 32); err != nil {
		t.Fatalf("frame_count=24 with configured max 32 = %v", err)
	}
	for configured, want := range map[int]int{0: 16, 1: 16, -5: 16, 16: 16, 24: 24, 9999: 256} {
		if got := EffectiveGIFMaxFrameCount(configured); got != want {
			t.Fatalf("EffectiveGIFMaxFrameCount(%d) = %d, want %d", configured, got, want)
		}
	}
}

func TestGIFPromptSuffixAndSize(t *testing.T) {
	suffix := gifPromptSuffix("gif", 12, 150)
	for _, want := range []string{"生成格式为 gif。", "frame_count: 12", "frame_duration_ms: 150"} {
		if !strings.Contains(suffix, want) {
			t.Fatalf("suffix %q missing %q", suffix, want)
		}
	}
	if got := gifPromptSuffix("gif", 0, 0); !strings.Contains(got, "frame_count: 9") || !strings.Contains(got, "frame_duration_ms: 200") {
		t.Fatalf("default suffix = %q", got)
	}
	if got := gifPromptSuffix("png", 9, 200); got != "" {
		t.Fatalf("png suffix = %q", got)
	}
	prompt := imagePrompt("一只猫", "512x512", "auto", "gif", 9, 200)
	if !strings.HasPrefix(prompt, "一只猫") || !strings.Contains(prompt, "生成格式为 gif。") {
		t.Fatalf("imagePrompt = %q", prompt)
	}
	for size, want := range map[string]string{
		"":          "512x512",
		"1024x1024": "512x512",
		"1024x576":  "512x288",
		"576x1024":  "288x512",
		"400x300":   "400x300",
		"bad":       "512x512",
	} {
		if got := normalizeGIFSize(size); got != want {
			t.Fatalf("normalizeGIFSize(%q) = %q, want %q", size, got, want)
		}
	}
}

func TestDetectImageFormat(t *testing.T) {
	gifData := makeAnimatedGIF(t, 2, 10)
	for _, test := range []struct {
		data []byte
		ext  string
		ct   string
		name string
	}{
		{gifData, ".gif", "image/gif", "gif"},
		{makeValidPNG(t, 1, 2, 3), ".png", "image/png", "png"},
		{[]byte{0xFF, 0xD8, 0xFF, 0xE0}, ".jpg", "image/jpeg", "jpeg"},
		{[]byte("RIFF\x00\x00\x00\x00WEBP"), ".webp", "image/webp", "webp"},
		{[]byte("unknown"), ".png", "image/png", "png"},
	} {
		ext, ct := DetectImageFormat(test.data)
		if ext != test.ext || ct != test.ct || ImageFormatName(test.data) != test.name {
			t.Fatalf("DetectImageFormat = %q,%q,%q want %q,%q,%q", ext, ct, ImageFormatName(test.data), test.ext, test.ct, test.name)
		}
	}
	if !IsGIFBytes(gifData) || IsGIFBytes(makeValidPNG(t, 1, 2, 3)) {
		t.Fatal("IsGIFBytes mismatch")
	}
}

func TestGIFFrameCountAndRewriteDelay(t *testing.T) {
	data := makeAnimatedGIF(t, 9, 5) // 每帧 50ms
	frames, err := GIFFrameCount(data)
	if err != nil || frames != 9 {
		t.Fatalf("GIFFrameCount = %d, %v", frames, err)
	}
	rewritten := RewriteGIFDelay(data, 200)
	if len(rewritten) != len(data) {
		t.Fatalf("in-place rewrite changed length: %d -> %d", len(data), len(rewritten))
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(rewritten))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Image) != 9 {
		t.Fatalf("decoded frames = %d", len(decoded.Image))
	}
	for i, delay := range decoded.Delay {
		if delay != 20 {
			t.Fatalf("frame %d delay = %d units, want 20 (200ms)", i, delay)
		}
	}
	// 四舍五入到 10ms 单位
	rounded, err := gif.DecodeAll(bytes.NewReader(RewriteGIFDelay(data, 205)))
	if err != nil {
		t.Fatal(err)
	}
	if rounded.Delay[0] != 21 {
		t.Fatalf("205ms delay = %d units, want 21", rounded.Delay[0])
	}
	// 解析失败原样返回
	garbage := []byte("GIF89a not really a gif")
	if got := RewriteGIFDelay(garbage, 200); !bytes.Equal(got, garbage) {
		t.Fatal("garbage should be returned unchanged")
	}
	if _, err := GIFFrameCount(garbage); err == nil {
		t.Fatal("garbage frame count should error")
	}
}

func TestRewriteGIFDelayInsertsMissingGCE(t *testing.T) {
	data := makeAnimatedGIF(t, 3, 5)
	frames, err := parseGIFFrames(data)
	if err != nil {
		t.Fatal(err)
	}
	// 剥掉所有 GCE 块（21 F9 04 packed delay(2) trans 00，共 8 字节，
	// delay 字段在块内偏移 4），模拟无 GCE 的 GIF
	stripped := data
	for i := len(frames) - 1; i >= 0; i-- {
		start := frames[i].delay - 4
		next := make([]byte, 0, len(stripped)-8)
		next = append(next, stripped[:start]...)
		next = append(next, stripped[start+8:]...)
		stripped = next
	}
	if count, err := GIFFrameCount(stripped); err != nil || count != 3 {
		t.Fatalf("stripped frame count = %d, %v", count, err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(RewriteGIFDelay(stripped, 300)))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Image) != 3 {
		t.Fatalf("decoded frames = %d", len(decoded.Image))
	}
	for i, delay := range decoded.Delay {
		if delay != 30 {
			t.Fatalf("frame %d delay = %d units, want 30 (300ms)", i, delay)
		}
	}
}

func TestImageSaveGIFAndThumbnail(t *testing.T) {
	ctx := context.Background()
	repo, err := repository.Open("sqlite:///" + filepath.Join(t.TempDir(), "gif.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg := &config.Config{Image: config.ImageSettings{Storage: config.ImageStorage{Mode: "local"}}}
	root := t.TempDir()
	svc := &ImageService{repo: repo, config: cfg, root: root}

	data := makeAnimatedGIF(t, 9, 20)
	stored, err := svc.Save(ctx, data, "http://localhost:8000", "橘猫挥爪")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(stored.Rel, ".gif") || !strings.HasSuffix(stored.URL, ".gif") {
		t.Fatalf("stored rel/url = %q %q, want .gif", stored.Rel, stored.URL)
	}
	if stored.ContentType != "image/gif" {
		t.Fatalf("stored content type = %q", stored.ContentType)
	}
	items, err := svc.List(ctx, "http://localhost:8000", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0]["content_type"] != "image/gif" {
		t.Fatalf("list items = %#v", items)
	}
	if items[0]["width"] == nil || items[0]["height"] == nil {
		t.Fatalf("gif dimensions missing: %#v", items[0])
	}
	thumb, err := svc.Thumbnail(ctx, stored.Rel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(thumb, "_thumbnail.png") {
		t.Fatalf("thumbnail = %q", thumb)
	}
	original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(stored.Rel)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, data) {
		t.Fatal("thumbnail overwrote the original GIF")
	}
	if !isImagePath("2026/01/01/x.gif") || isImagePath("2026/01/01/x_thumbnail.png") {
		t.Fatal("isImagePath gif/thumbnail mismatch")
	}
}

func TestImagesGIFRouteAndModelValidation(t *testing.T) {
	cfg := &config.Config{ImageModelName: "gpt-image-2.6"}
	svc := &AIService{config: cfg}
	for _, model := range []string{"gpt-image-2.6", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst"} {
		if !svc.IsImageModel(model) {
			t.Fatalf("IsImageModel(%q) = false", model)
		}
	}
	if svc.IsImageModel("gpt-image-2.5") {
		t.Fatal("IsImageModel(gpt-image-2.5) = true")
	}
	// 密钥只有 codex 线路时 GIF 应提前报错，不进选号
	callLog := &CallLog{identity: Identity{Routes: []string{"codex"}}, detail: map[string]any{}}
	_, err := svc.Images(context.Background(), ImageRequest{Prompt: "猫", Model: "gpt-image-2.6-flare", Count: 1, OutputFormat: "gif"}, callLog)
	var imageErr *ImageError
	if !errors.As(err, &imageErr) || imageErr.Param != "output_format" {
		t.Fatalf("codex-only gif error = %v, want param=output_format", err)
	}
}

func TestImageGenerationSettingsAspectRatios(t *testing.T) {
	cases := map[string]string{
		"1024x1024": "1:1",
		"1536x1024": "3:2",
		"1024x1536": "2:3",
		"1365x1024": "4:3",
		"1024x1365": "3:4",
		"1920x1088": "16:9",
		"1088x1920": "9:16",
	}
	for size, want := range cases {
		settings := imageGenerationSettings(size)
		if settings == nil || settings["aspect_ratio"] != want {
			t.Fatalf("size %s: got %v, want aspect_ratio %s", size, settings, want)
		}
	}
	if imageGenerationSettings("auto") != nil {
		t.Fatal("auto size should not set aspect_ratio")
	}
}
