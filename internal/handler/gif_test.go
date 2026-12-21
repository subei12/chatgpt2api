package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/basketikun/chatgpt2api/internal/service"
	"github.com/gin-gonic/gin"
)

func TestParseImageRequestGIFJSON(t *testing.T) {
	request, err := parseJSONImageRequest(t, "/v1/images/generations", map[string]any{
		"model": "gpt-image-2.6-flare", "prompt": "橘猫挥爪", "output_format": "gif",
		"frame_count": 12, "frame_duration_ms": "150", "size": "1024x576",
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.OutputFormat != "gif" || request.FrameCount != 12 || request.FrameDurationMs != 150 {
		t.Fatalf("gif fields = %+v", request)
	}
	image := base64.StdEncoding.EncodeToString([]byte("image"))
	edit, err := parseJSONImageRequest(t, "/v1/images/edits", map[string]any{
		"model": "gpt-image-2.6-sunburst", "prompt": "让它动起来", "image": image,
		"output_format": "gif", "frame_count": 9, "frame_duration_ms": 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if edit.OutputFormat != "gif" || len(edit.Images) != 1 {
		t.Fatalf("edit gif fields = %+v", edit)
	}
}

func TestParseImageRequestGIFMultipart(t *testing.T) {
	body := bytes.NewBuffer(nil)
	writer := multipart.NewWriter(body)
	for field, value := range map[string]string{
		"model": "gpt-image-2.6", "prompt": "让它动起来", "output_format": "gif",
		"frame_count": "9", "frame_duration_ms": "200",
	} {
		if err := writer.WriteField(field, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("image", "cat.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("image")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	context := testContext(httptest.NewRequest(http.MethodPost, "/v1/images/edits", body))
	context.Request.Header.Set("Content-Type", writer.FormDataContentType())
	request, err := parseImageRequest(context)
	if err != nil {
		t.Fatal(err)
	}
	if request.OutputFormat != "gif" || request.FrameCount != 9 || request.FrameDurationMs != 200 {
		t.Fatalf("multipart gif fields = %+v", request)
	}
}

func TestParseImageRequestGIFValidation(t *testing.T) {
	image := base64.StdEncoding.EncodeToString([]byte("image"))
	for _, test := range []struct {
		name  string
		path  string
		body  map[string]any
		param string
	}{
		{"jpeg format", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "jpeg"}, "output_format"},
		{"webp format", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "webp"}, "output_format"},
		{"svg format", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "svg"}, "output_format"},
		{"frame without gif", "/v1/images/generations", map[string]any{"prompt": "x", "frame_count": 9}, "frame_count"},
		{"duration without gif", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "png", "frame_duration_ms": 200}, "frame_duration_ms"},
		{"frame too many", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "gif", "frame_count": 17}, "frame_count"},
		{"duration too long", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "gif", "frame_duration_ms": 3000}, "frame_duration_ms"},
		{"gif stream", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "gif", "stream": true}, "stream"},
		{"gif partial", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "gif", "partial_images": 2}, "partial_images"},
		{"gif compression", "/v1/images/generations", map[string]any{"prompt": "x", "output_format": "gif", "output_compression": 50}, "output_compression"},
		{"gif wrong model", "/v1/images/generations", map[string]any{"model": "gpt-image-2.5", "prompt": "x", "output_format": "gif"}, "model"},
		{"gif mask", "/v1/images/edits", map[string]any{"prompt": "x", "image": image, "mask": image, "output_format": "gif"}, "mask"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseJSONImageRequest(t, test.path, test.body)
			var imageErr *service.ImageError
			if !errors.As(err, &imageErr) {
				t.Fatalf("error = %v, want ImageError", err)
			}
			if imageErr.Param != test.param || imageErr.Status != 400 || imageErr.Type != "invalid_request_error" {
				t.Fatalf("error = %+v, want 400 invalid_request_error param=%s", imageErr, test.param)
			}
		})
	}
}

func TestImagesErrorShapeOpenAI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &AIHandler{}
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	body, _ := json.Marshal(map[string]any{"prompt": "x", "output_format": "jpeg"})
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	context.Request.Header.Set("Content-Type", "application/json")
	handler.images(context)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	errObj, _ := payload["error"].(map[string]any)
	if errObj == nil || errObj["param"] != "output_format" || errObj["type"] != "invalid_request_error" || errObj["message"] == "" || errObj["code"] == "" {
		t.Fatalf("error shape = %#v", payload)
	}
	if _, hasDetail := payload["detail"]; hasDetail {
		t.Fatalf("should not use detail shape: %#v", payload)
	}
}

func TestTaskImageGenerationGIFValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &TaskHandler{}
	for _, body := range []map[string]any{
		{"prompt": "x", "output_format": "jpeg"},
		{"prompt": "x", "frame_count": 9},
		{"prompt": "x", "output_format": "gif", "frame_count": 99},
		{"prompt": "x", "model": "gpt-image-2.5", "output_format": "gif"},
	} {
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		data, _ := json.Marshal(body)
		context.Request = httptest.NewRequest(http.MethodPost, "/api/tasks/image-generation", bytes.NewReader(data))
		context.Request.Header.Set("Content-Type", "application/json")
		handler.imageGeneration(context)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %v status = %d, resp = %s", body, recorder.Code, recorder.Body.String())
		}
		if !strings.Contains(recorder.Body.String(), "error") {
			t.Fatalf("body %v resp = %s", body, recorder.Body.String())
		}
	}
}
