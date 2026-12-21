package service

// GIF 生图支持（仅 Web 线路）。
//
// 机制说明：ChatGPT 网页端 picture_v2 没有结构化的 output_format 参数，
// 与 yukkcat Python 版一致，这里把 "生成格式为 gif。/ frame_count: N /
// frame_duration_ms: N" 拼进提示词，等上游回 GIF 资产后原样保留字节。
// 因此帧数是提示词请求而非保证：generateImage 下载后会校验魔数与帧数，
// 不符时换号重试一次，仍不符报错，绝不把静态图冒充 GIF 返回。
// 帧间隔则在本地改写 GIF 每帧的 delay 字段，保证与请求一致。
// Codex 线路的 image_generation 工具写死 output_format=png，GIF 请求
// 在选号时强制走 web 线路，Codex 分支对 GIF 不可达。

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// GIF 模型白名单。Web 线路实际用的上游模型是 config.DefaultModel，
// 这些名字只是校验关口；裸名 gpt-image-2.6 是自有别名，
// -flare / -sunburst 与 OpenAI 官方模型名一致。
var gifModels = map[string]bool{
	"gpt-image-2.6":          true,
	"gpt-image-2.6-flare":    true,
	"gpt-image-2.6-sunburst": true,
}

// IsGIFModel 报告模型是否允许出 GIF。
func IsGIFModel(model string) bool {
	return gifModels[strings.ToLower(strings.TrimSpace(model))]
}

// GIF 参数范围与默认值，默认与 OpenAI Images API 一致。
// 最高帧数可通过配置 image.gif_max_frame_count 调高（Web 上游实测
// 支持超过 16 帧，但帧数越多单帧尺寸越小）；默认帧数仍为 9。
const (
	DefaultGIFrameCount      = 9
	DefaultGIFrameDurationMs = 200
	MinGIFrameCount          = 2
	MaxGIFrameCount          = 16
	MinGIFrameDurationMs     = 20
	MaxGIFrameDurationMs     = 2000
	// GIFSize 是未指定尺寸时的 GIF 默认尺寸。上游内部把多帧拼成一张
	// sheet 生成，1024x1024 会超像素预算；非方形按宽高比缩到 512
	// 长边（Web 线路传给上游的只有宽高比枚举，精确像素到不了上游）。
	GIFSize = "512x512"
)

// GIF 不符重试的错误码，Images() 据此把换号重试限制为最多一次。
const (
	ErrCodeGIFFormatMismatch     = "gif_format_mismatch"
	ErrCodeGIFFrameCountMismatch = "gif_frame_count_mismatch"
)

// invalidParamError 构造 OpenAI 形状的参数错误（400 + param 字段）。
func invalidParamError(param string, format string, args ...any) *ImageError {
	return &ImageError{
		Err:    fmt.Errorf(format, args...),
		Status: http.StatusBadRequest,
		Type:   "invalid_request_error",
		Code:   "invalid_value",
		Param:  param,
	}
}

// NormalizeOutputFormat 只接受空（默认 png）、png、gif。
// jpeg/webp/svg 等明确报错，不静默降级成 PNG。
func NormalizeOutputFormat(value string) (string, error) {
	text := strings.ToLower(strings.TrimSpace(value))
	switch text {
	case "", "png", "gif":
		return text, nil
	default:
		return "", invalidParamError("output_format", "Invalid value: '%s'. 'output_format' must be one of 'png' or 'gif'", value)
	}
}

// ParseGIFInt 解析 frame_count / frame_duration_ms 等整数参数，
// 兼容 JSON 的 float64/string 与 multipart 的 string。
// ok=false 表示未传；传了但不是整数或超范围则报错并带 param。
func ParseGIFInt(value any, field string, min, max int) (int, bool, error) {
	if value == nil {
		return 0, false, nil
	}
	var text string
	switch v := value.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, false, invalidParamError(field, "'%s' must be an integer", field)
		}
		text = strconv.Itoa(int(v))
	case string:
		text = strings.TrimSpace(v)
		if text == "" {
			return 0, false, nil
		}
	case int:
		text = strconv.Itoa(v)
	default:
		return 0, false, invalidParamError(field, "'%s' must be an integer", field)
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0, false, invalidParamError(field, "'%s' must be an integer", field)
	}
	if n < min || n > max {
		return 0, false, invalidParamError(field, "'%s' must be between %d and %d", field, min, max)
	}
	return n, true, nil
}

// EffectiveGIFMaxFrameCount 把配置的 GIF 最高帧数归一化：
// 未配置或小于最小帧数时用官方上限 16，超过 256 时封顶防误填。
func EffectiveGIFMaxFrameCount(configured int) int {
	if configured < MinGIFrameCount {
		return MaxGIFrameCount
	}
	if configured > 256 {
		return 256
	}
	return configured
}

// ValidateImageOutputRequest 校验 output_format 及 GIF 相关参数组合。
// maxFrameCount 为配置的 GIF 最高帧数（<=0 时用官方上限 16）。
// model 可为 "" 或 "auto"（尚未归一化时放行，Images() 归一化后会再校验）。
func ValidateImageOutputRequest(request ImageRequest, maxFrameCount int) error {
	maxFrameCount = EffectiveGIFMaxFrameCount(maxFrameCount)
	format, err := NormalizeOutputFormat(request.OutputFormat)
	if err != nil {
		return err
	}
	if request.FrameCount != 0 {
		if format != "gif" {
			return invalidParamError("frame_count", "'frame_count' is only supported when 'output_format' is 'gif'")
		}
		if request.FrameCount < MinGIFrameCount || request.FrameCount > maxFrameCount {
			return invalidParamError("frame_count", "'frame_count' must be between %d and %d", MinGIFrameCount, maxFrameCount)
		}
	}
	if request.FrameDurationMs != 0 {
		if format != "gif" {
			return invalidParamError("frame_duration_ms", "'frame_duration_ms' is only supported when 'output_format' is 'gif'")
		}
		if request.FrameDurationMs < MinGIFrameDurationMs || request.FrameDurationMs > MaxGIFrameDurationMs {
			return invalidParamError("frame_duration_ms", "'frame_duration_ms' must be between %d and %d", MinGIFrameDurationMs, MaxGIFrameDurationMs)
		}
	}
	if request.PartialImages < 0 || request.PartialImages > 3 {
		return invalidParamError("partial_images", "'partial_images' must be between 0 and 3")
	}
	if request.OutputCompression != nil && (*request.OutputCompression < 0 || *request.OutputCompression > 100) {
		return invalidParamError("output_compression", "'output_compression' must be between 0 and 100")
	}
	if format != "gif" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(request.Model)) {
	case "", "auto":
	default:
		if !IsGIFModel(request.Model) {
			return invalidParamError("model", "GIF output is not enabled for this image model: %s", request.Model)
		}
	}
	if request.Stream {
		return invalidParamError("stream", "GIF output does not support stream=true")
	}
	if len(request.Masks) > 0 {
		return invalidParamError("mask", "GIF output does not support mask")
	}
	if request.PartialImages > 0 {
		return invalidParamError("partial_images", "GIF output does not support partial_images")
	}
	if request.OutputCompression != nil {
		return invalidParamError("output_compression", "GIF output does not support output_compression")
	}
	return nil
}

// IsGIF 报告请求是否要求 GIF 输出。
func (r ImageRequest) IsGIF() bool {
	return strings.EqualFold(strings.TrimSpace(r.OutputFormat), "gif")
}

// normalizeGIFSize 按宽高比把长边缩到 512：1024x576 -> 512x288。
// 空或非法尺寸回落到 GIFSize，长边已不超过 512 的原样保留。
func normalizeGIFSize(size string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(size)), "x")
	if len(parts) != 2 {
		return GIFSize
	}
	width, widthErr := strconv.Atoi(strings.TrimSpace(parts[0]))
	height, heightErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
		return GIFSize
	}
	long := width
	if height > long {
		long = height
	}
	if long <= 512 {
		return fmt.Sprintf("%dx%d", width, height)
	}
	scale := 512.0 / float64(long)
	scaledW := int(float64(width)*scale + 0.5)
	scaledH := int(float64(height)*scale + 0.5)
	if scaledW < 1 {
		scaledW = 1
	}
	if scaledH < 1 {
		scaledH = 1
	}
	return fmt.Sprintf("%dx%d", scaledW, scaledH)
}

// gifPromptSuffix 是拼进提示词的 GIF 指令，非 GIF 时为空。
func gifPromptSuffix(outputFormat string, frameCount, frameDurationMs int) string {
	if !strings.EqualFold(strings.TrimSpace(outputFormat), "gif") {
		return ""
	}
	if frameCount == 0 {
		frameCount = DefaultGIFrameCount
	}
	if frameDurationMs == 0 {
		frameDurationMs = DefaultGIFrameDurationMs
	}
	return fmt.Sprintf("生成格式为 gif。\nframe_count: %d\nframe_duration_ms: %d", frameCount, frameDurationMs)
}

// DetectImageFormat 按魔数嗅探真实格式，返回扩展名与 Content-Type。
// 未知数据回落 PNG，保持旧行为。
func DetectImageFormat(data []byte) (ext, contentType string) {
	switch {
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return ".gif", "image/gif"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}):
		return ".png", "image/png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg", "image/jpeg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp", "image/webp"
	default:
		return ".png", "image/png"
	}
}

// ImageFormatName 按魔数返回 OpenAI output_format 风格的格式名。
func ImageFormatName(data []byte) string {
	ext, _ := DetectImageFormat(data)
	switch ext {
	case ".gif":
		return "gif"
	case ".jpg":
		return "jpeg"
	case ".webp":
		return "webp"
	default:
		return "png"
	}
}

// IsGIFBytes 报告数据是否为 GIF。
func IsGIFBytes(data []byte) bool {
	ext, _ := DetectImageFormat(data)
	return ext == ".gif"
}

// imageExtensionForFormat 把实际格式名/Content-Type 映射回扩展名。
func imageExtensionForFormat(format, contentType string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "gif":
		return ".gif"
	case "jpeg", "jpg":
		return ".jpg"
	case "webp":
		return ".webp"
	case "png":
		return ".png"
	}
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image/gif":
		return ".gif"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

// gifFrame 描述一帧在文件中的位置：图像描述符偏移，
// 以及其前置 Graphic Control Extension 中 delay 字段的偏移（-1 表示无）。
type gifFrame struct {
	descriptor int
	delay      int
}

// parseGIFFrames 遍历 GIF 块结构，返回每帧的位置。结构损坏时报错。
func parseGIFFrames(data []byte) ([]gifFrame, error) {
	if len(data) < 13 || !IsGIFBytes(data) {
		return nil, fmt.Errorf("not a GIF file")
	}
	pos := 6 // 文件头
	// Logical Screen Descriptor：宽高各 2 字节 + packed + 背景 + 宽高比
	packed := data[pos+4]
	pos += 7
	if packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1)) // Global Color Table
	}
	frames := []gifFrame{}
	pendingDelay := -1
	skipSubBlocks := func() error {
		for {
			if pos >= len(data) {
				return fmt.Errorf("truncated GIF sub-blocks")
			}
			size := int(data[pos])
			pos++
			if size == 0 {
				return nil
			}
			pos += size
			if pos > len(data) {
				return fmt.Errorf("truncated GIF sub-blocks")
			}
		}
	}
	for pos < len(data) {
		switch data[pos] {
		case 0x3B: // Trailer
			return frames, nil
		case 0x21: // Extension
			if pos+1 >= len(data) {
				return nil, fmt.Errorf("truncated GIF extension")
			}
			label := data[pos+1]
			pos += 2
			if label == 0xF9 { // Graphic Control Extension，固定 4 字节块
				if pos+6 > len(data) || data[pos] != 4 {
					return nil, fmt.Errorf("invalid graphic control extension")
				}
				// 块内容：packed(1) delay(2, LE) transparent index(1)，再加终止符
				pendingDelay = pos + 2
				pos += 6
				continue
			}
			if err := skipSubBlocks(); err != nil {
				return nil, err
			}
		case 0x2C: // Image Descriptor
			if pos+10 > len(data) {
				return nil, fmt.Errorf("truncated image descriptor")
			}
			frame := gifFrame{descriptor: pos, delay: pendingDelay}
			pendingDelay = -1
			packed := data[pos+9]
			pos += 10
			if packed&0x80 != 0 {
				pos += 3 * (1 << ((packed & 0x07) + 1)) // Local Color Table
			}
			if pos >= len(data) {
				return nil, fmt.Errorf("truncated image data")
			}
			pos++ // LZW 最小码长
			if err := skipSubBlocks(); err != nil {
				return nil, err
			}
			frames = append(frames, frame)
		default:
			return nil, fmt.Errorf("unknown GIF block 0x%02x at %d", data[pos], pos)
		}
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("no GIF frames found")
	}
	return frames, nil
}

// GIFFrameCount 统计 GIF 帧数。
func GIFFrameCount(data []byte) (int, error) {
	frames, err := parseGIFFrames(data)
	if err != nil {
		return 0, err
	}
	return len(frames), nil
}

// RewriteGIFDelay 把每帧 delay 改写为请求的帧间隔（四舍五入到 10ms 单位）。
// 优先原地改字节保留原画质；帧前没有 GCE 时插入一个最小 GCE 块。
// 解析失败则原样返回。
func RewriteGIFDelay(data []byte, frameDurationMs int) []byte {
	if frameDurationMs <= 0 {
		return data
	}
	frames, err := parseGIFFrames(data)
	if err != nil || len(frames) == 0 {
		return data
	}
	units := (frameDurationMs + 5) / 10
	if units < 1 {
		units = 1
	}
	if units > 0xFFFF {
		units = 0xFFFF
	}
	lo, hi := byte(units), byte(units>>8)
	needsInsert := false
	for _, frame := range frames {
		if frame.delay < 0 {
			needsInsert = true
			break
		}
	}
	if !needsInsert {
		out := make([]byte, len(data))
		copy(out, data)
		for _, frame := range frames {
			out[frame.delay], out[frame.delay+1] = lo, hi
		}
		return out
	}
	out := make([]byte, 0, len(data)+8*len(frames))
	last := 0
	for _, frame := range frames {
		if frame.delay >= 0 {
			continue
		}
		out = append(out, data[last:frame.descriptor]...)
		out = append(out, 0x21, 0xF9, 0x04, 0x00, lo, hi, 0x00, 0x00)
		last = frame.descriptor
	}
	out = append(out, data[last:]...)
	// 已有 GCE 的帧在拼接后偏移变了，重新解析再原地改写。
	reparsed, err := parseGIFFrames(out)
	if err != nil {
		return data
	}
	for _, frame := range reparsed {
		if frame.delay >= 0 {
			out[frame.delay], out[frame.delay+1] = lo, hi
		}
	}
	return out
}

// isGIFMismatchError 报告错误是否为 GIF 格式/帧数不符（可换号重试一次）。
func isGIFMismatchError(err error) bool {
	var imageErr *ImageError
	if !errors.As(err, &imageErr) {
		return false
	}
	return imageErr.Code == ErrCodeGIFFormatMismatch || imageErr.Code == ErrCodeGIFFrameCountMismatch
}
