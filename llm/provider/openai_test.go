package provider

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
)

const (
	localBaseURL = "http://127.0.0.1:3425/v1"
	localAPIKey  = "local"
	localModel   = "opencode-go/mimo-v2.6-pro"
)

func TestOpenAILocal(t *testing.T) {
	p := localOpenAI()
	ctx, cancel := localCtx(t)
	defer cancel()
	req := llm.Request{
		MaxTokens: 64,
		Messages: []llm.Turn{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "Reply with the single word pong."}},
		}},
	}

	msg, err := p.Complete(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(msg.Text()), "pong") {
		t.Fatalf("complete text = %q", msg.Text())
	}
	if msg.Usage.Output == 0 {
		t.Fatalf("complete usage = %+v", msg.Usage)
	}

	text, done := localStream(t, ctx, p, req)
	if !strings.Contains(strings.ToLower(text), "pong") || done.Text() == "" {
		t.Fatalf("stream text = %q done = %q", text, done.Text())
	}
	if done.Usage.Output == 0 {
		t.Fatalf("stream usage = %+v", done.Usage)
	}
}

func TestOpenAILocalThinking(t *testing.T) {
	p := localOpenAI()
	req := llm.Request{
		Thinking:        true,
		ReasoningEffort: llm.EffortMedium,
		MaxTokens:       256,
		Messages: []llm.Turn{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "What is 17*23? Think step by step, then reply with only the number."}},
		}},
	}
	ctx, cancel := localCtx(t)
	defer cancel()
	msg, err := p.Complete(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Text(), "391") || msg.Thinking() == "" || msg.Usage.Reasoning == 0 {
		t.Fatalf("complete text = %q usage = %+v thinking = %q", msg.Text(), msg.Usage, msg.Thinking())
	}

	text, done := localStream(t, ctx, p, req)
	if !strings.Contains(text, "391") || done.Thinking() == "" || done.Usage.Reasoning == 0 {
		t.Fatalf("stream text = %q usage = %+v thinking = %q", text, done.Usage, done.Thinking())
	}
}

func TestOpenAIEffort(t *testing.T) {
	got := map[llm.Effort]string{
		llm.EffortLow: "low", llm.EffortMedium: "high", llm.EffortHigh: "high",
		llm.EffortXHigh: "high", llm.EffortMax: "max", llm.EffortUltra: "max", "": "high",
	}
	for requested, want := range got {
		if openAIEffort(requested) != want {
			t.Fatalf("%s -> %s, want %s", requested, openAIEffort(requested), want)
		}
	}
}
func TestOpenAILocalImage(t *testing.T) {
	p := localOpenAI()
	if !p.SupportsImage() {
		t.Fatal("openai should accept images")
	}
	req := llm.Request{
		MaxTokens: 256,
		Messages: []llm.Turn{{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{
				{Type: llm.BlockText, Text: "What color is this square? Reply with one word."},
				{Type: llm.BlockImage, MediaType: "image/png", Data: solidPNG(t, color.RGBA{R: 220, A: 255})},
			},
		}},
	}

	ctx, cancel := localCtx(t)
	defer cancel()
	msg, err := p.Complete(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(msg.Text()), "red") || msg.Usage.Output == 0 {
		t.Fatalf("complete text = %q usage = %+v", msg.Text(), msg.Usage)
	}

	text, done := localStream(t, ctx, p, req)
	if !strings.Contains(strings.ToLower(text), "red") || done.Usage.Output == 0 {
		t.Fatalf("stream text = %q usage = %+v", text, done.Usage)
	}
}

func localOpenAI() OpenAI {
	return NewOpenAIProvider(localBaseURL, localAPIKey, localModel)
}

func localCtx(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 90*time.Second)
}

func localStream(t *testing.T, ctx context.Context, p OpenAI, req llm.Request) (string, llm.Message) {
	t.Helper()
	var text string
	var done llm.Message
	for event, err := range p.Stream(ctx, req) {
		if err != nil {
			t.Fatal(err)
		}
		if event.Type == llm.EventTextDelta {
			text += event.Text
		}
		if event.Type == llm.EventDone {
			done = event.Message
		}
	}
	return text, done
}

func solidPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
