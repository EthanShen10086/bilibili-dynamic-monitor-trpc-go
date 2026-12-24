package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-go/client"
	"trpc.group/trpc-go/trpc-go/codec"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/transcriptpb"
)

const defaultTranscriptTarget = "ip://127.0.0.1:19049"

// newTraceID 生成 32 位十六进制 trace id（W3C trace-id 格式），随 tRPC 元数据传给转写服务。
func newTraceID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString(b)
	}
	return hex.EncodeToString(b)
}

type traceCtxKey struct{}

func withTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceCtxKey{}, id)
}

func traceIDFrom(ctx context.Context) string {
	id, ok := ctx.Value(traceCtxKey{}).(string)
	if !ok {
		return ""
	}
	return id
}

type transcriptSubmitter interface {
	SubmitVideoJob(ctx context.Context, req transcriptVideoJob) error
}

type transcriptVideoJob struct {
	BVID          string
	Title         string
	DisplayName   string
	PublishTime   string
	SourceEventID string
}

type trpcTranscriptClient struct {
	proxy   transcriptpb.TranscriptServiceClientProxy
	timeout time.Duration
}

func newTRPCTranscriptClient(cfg Config) *trpcTranscriptClient {
	target := strings.TrimSpace(cfg.TranscriptTarget)
	if target == "" {
		target = defaultTranscriptTarget
	}
	timeout := cfg.TranscriptTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	opts := []client.Option{
		client.WithTarget(target),
		client.WithProtocol("trpc"),
		client.WithNetwork("tcp"),
		client.WithTimeout(timeout),
		client.WithServiceName(transcriptpb.TranscriptServiceName),
	}
	if token := strings.TrimSpace(cfg.TranscriptToken); token != "" {
		opts = append(opts, client.WithMetaData("authorization", []byte("Bearer "+token)))
	}
	return &trpcTranscriptClient{
		proxy:   transcriptpb.NewTranscriptServiceClientProxy(opts...),
		timeout: timeout,
	}
}

func (c *trpcTranscriptClient) SubmitVideoJob(ctx context.Context, req transcriptVideoJob) error {
	if c == nil || c.proxy == nil {
		return fmt.Errorf("转写客户端未初始化")
	}
	if _, ok := ctx.Deadline(); !ok && c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	traceID := traceIDFrom(ctx)
	if traceID == "" {
		traceID = newTraceID()
	}
	rsp, err := c.proxy.SubmitVideoJob(ctx, &transcriptpb.SubmitVideoJobRequest{
		Bvid:          req.BVID,
		Title:         req.Title,
		DisplayName:   req.DisplayName,
		PublishTime:   req.PublishTime,
		SourceEventId: req.SourceEventID,
	}, client.WithMetaData("trace_id", []byte(traceID)),
		client.WithMetaData("x-trace-id", []byte(traceID)),
		client.WithMetaData("traceparent", []byte("00-"+traceID+"-"+newTraceID()[:16]+"-01")))
	if err != nil {
		return err
	}
	if echoed := string(codec.Message(ctx).ClientMetaData()["trace_id"]); echoed != "" && echoed != traceID {
		return fmt.Errorf("转写服务返回的 trace_id 不一致")
	}
	if rsp == nil {
		return fmt.Errorf("转写服务返回空响应")
	}
	if !rsp.Ok {
		if strings.TrimSpace(rsp.Error) != "" {
			return fmt.Errorf("转写服务拒绝任务: %s", rsp.Error)
		}
		return fmt.Errorf("转写服务拒绝任务")
	}
	return nil
}

func (a *app) maybeSubmitTranscript(current post) {
	if a == nil || a.Transcript == nil || !current.Video {
		return
	}
	bvid := videoBVID(current)
	if bvid == "" {
		return
	}
	job := transcriptVideoJob{
		BVID:          bvid,
		Title:         videoTitle(current),
		DisplayName:   a.Config.Name(current.Author),
		PublishTime:   current.When(),
		SourceEventID: transcriptSourceEventID(bvid, current.ID),
	}
	timeout := a.Config.TranscriptTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	root := a.Config.Root
	submitter := a.Transcript
	go func() {
		defer recoverAndLog("transcript_submit")
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		traceID := newTraceID()
		ctx = withTraceID(ctx, traceID)
		if err := submitter.SubmitVideoJob(ctx, job); err != nil {
			Event(root, "transcript_submit_failed", map[string]any{
				"opus_id":         current.ID,
				"bvid":            bvid,
				"source_event_id": job.SourceEventID,
				"trace_id":        traceID,
				"reason":          safeLogReason(err),
			})
			return
		}
		Event(root, "transcript_submit_ok", map[string]any{
			"opus_id":         current.ID,
			"bvid":            bvid,
			"source_event_id": job.SourceEventID,
			"trace_id":        traceID,
		})
	}()
}

func videoBVID(p post) string {
	if bvid := strings.TrimSpace(p.Bvid); bvid != "" {
		return bvid
	}
	return bvidFromLink(p.Link())
}

func bvidFromLink(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	if strings.HasPrefix(link, "//") {
		link = "https:" + link
	}
	const marker = "/video/"
	i := strings.Index(link, marker)
	if i < 0 {
		return ""
	}
	rest := link[i+len(marker):]
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		rest = rest[:j]
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "BV") || strings.HasPrefix(rest, "bv") {
		return rest
	}
	return ""
}

func videoTitle(p post) string {
	if title := strings.TrimSpace(p.Summary); title != "" {
		return title
	}
	lead, _ := splitLead(p.Text)
	if lead != "" {
		return lead
	}
	return strings.TrimSpace(p.Text)
}

func transcriptSourceEventID(bvid, opusID string) string {
	if bvid != "" {
		return "video-" + bvid
	}
	if opusID != "" {
		return "dynamic-" + opusID
	}
	return ""
}
