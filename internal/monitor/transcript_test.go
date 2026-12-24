package monitor

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"trpc.group/trpc-go/trpc-go/client"
	"trpc.group/trpc-go/trpc-go/codec"
	"trpc.group/trpc-go/trpc-go/server"
	"trpc.group/trpc-go/trpc-go/transport"

	"github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go/internal/transcriptpb"
)

func TestSubmitVideoJobRequestWireFields(t *testing.T) {
	req := &transcriptpb.SubmitVideoJobRequest{
		Bvid:          "BV1xx",
		Title:         "一条视频",
		DisplayName:   "呆咪",
		PublishTime:   "2026-12-16 11:32",
		SourceEventId: "video-BV1xx",
	}
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded transcriptpb.SubmitVideoJobRequest
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.GetBvid() != "BV1xx" || decoded.GetTitle() != "一条视频" || decoded.GetDisplayName() != "呆咪" || decoded.GetPublishTime() != "2026-12-16 11:32" || decoded.GetSourceEventId() != "video-BV1xx" {
		t.Fatalf("bvid=%s title=%s display=%s time=%s event=%s", decoded.GetBvid(), decoded.GetTitle(), decoded.GetDisplayName(), decoded.GetPublishTime(), decoded.GetSourceEventId())
	}
	found := false
	for _, method := range transcriptpb.TranscriptServiceServer_ServiceDesc.Methods {
		if method.Name == "/trpc.transcript.v1.TranscriptService/SubmitVideoJob" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("missing SubmitVideoJob rpc path")
	}
}

func TestTRPCSubmitVideoJobTalksToMockServerWithBearer(t *testing.T) {
	mock := &mockTranscriptService{ok: true, created: true}
	addr, stop := startMockTranscriptServer(t, mock)
	defer stop()

	cli := newTestTRPCTranscriptClient(Config{
		TranscriptEnabled: true,
		TranscriptTarget:  "ip://" + addr,
		TranscriptTimeout: 3 * time.Second,
		TranscriptToken:   "secret-token",
	})
	err := cli.SubmitVideoJob(context.Background(), transcriptVideoJob{
		BVID:          "BV1xx",
		Title:         "一条视频",
		DisplayName:   "呆咪",
		PublishTime:   "2026-12-16 11:32",
		SourceEventID: "video-BV1xx",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := mock.snapshot()
	if got.req == nil || got.req.GetBvid() != "BV1xx" || got.req.GetTitle() != "一条视频" || got.req.GetDisplayName() != "呆咪" || got.req.GetPublishTime() != "2026-12-16 11:32" || got.req.GetSourceEventId() != "video-BV1xx" {
		t.Fatalf("request bvid=%s title=%s display=%s time=%s event=%s", got.req.GetBvid(), got.req.GetTitle(), got.req.GetDisplayName(), got.req.GetPublishTime(), got.req.GetSourceEventId())
	}
	if got.auth != "Bearer secret-token" {
		t.Fatalf("auth %q", got.auth)
	}
	if got.rpc != "/trpc.transcript.v1.TranscriptService/SubmitVideoJob" {
		t.Fatalf("rpc %q", got.rpc)
	}
}

func TestTRPCSubmitVideoJobOmitsAuthWhenTokenEmpty(t *testing.T) {
	mock := &mockTranscriptService{ok: true}
	addr, stop := startMockTranscriptServer(t, mock)
	defer stop()

	cli := newTestTRPCTranscriptClient(Config{
		TranscriptTarget:  "ip://" + addr,
		TranscriptTimeout: 3 * time.Second,
	})
	if err := cli.SubmitVideoJob(context.Background(), transcriptVideoJob{BVID: "BV1yy", SourceEventID: "video-BV1yy"}); err != nil {
		t.Fatal(err)
	}
	if mock.snapshot().auth != "" {
		t.Fatalf("unexpected auth %q", mock.snapshot().auth)
	}
}

func TestNewVideoDynamicSubmitsTranscriptJob(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	fake := &memTranscript{done: make(chan transcriptVideoJob, 1)}
	video := post{
		ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介",
		PubTS: 1797328440, Video: true, Bvid: "BV1xx", Ready: true,
		Jump: "https://www.bilibili.com/video/BV1xx",
	}
	src := &memSource{items: []post{video}, details: map[string]post{"9": video}}
	send := &memSend{}
	app := &app{
		Config: Config{
			Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour,
			Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test", TranscriptTimeout: 2 * time.Second,
		},
		Store: st, Source: src, Send: send, Transcript: fake,
		Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Title != "📢 呆咪 发布了新视频" {
		t.Fatalf("feishu cards %+v", send.cards)
	}
	select {
	case job := <-fake.done:
		if job.BVID != "BV1xx" || job.Title != "一条视频" || job.DisplayName != "呆咪" || job.SourceEventID != "video-BV1xx" || job.PublishTime == "" {
			t.Fatalf("job %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("transcript submit was not called")
	}
}

func TestNewVideoDynamicCallsRealTRPCSubmitVideoJob(t *testing.T) {
	mock := &mockTranscriptService{ok: true, created: true}
	addr, stop := startMockTranscriptServer(t, mock)
	defer stop()

	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	video := post{
		ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介",
		PubTS: 1797328440, Video: true, Bvid: "BV1xx", Ready: true,
		Jump: "https://www.bilibili.com/video/BV1xx",
	}
	src := &memSource{items: []post{video}, details: map[string]post{"9": video}}
	send := &memSend{}
	cfg := Config{
		Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour,
		Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test", TranscriptEnabled: true,
		TranscriptTarget: "ip://" + addr, TranscriptTimeout: 3 * time.Second, TranscriptToken: "poll-token",
	}
	app := &app{
		Config: cfg, Store: st, Source: src, Send: send,
		Transcript: newTestTRPCTranscriptClient(cfg),
		Now:        func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Title != "📢 呆咪 发布了新视频" {
		t.Fatalf("feishu cards %+v", send.cards)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := mock.snapshot()
		if got.req != nil {
			if got.req.GetBvid() != "BV1xx" || got.req.GetSourceEventId() != "video-BV1xx" || got.auth != "Bearer poll-token" {
				t.Fatalf("rpc bvid=%s event=%s auth=%s", got.req.GetBvid(), got.req.GetSourceEventId(), got.auth)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("new video dynamic did not call SubmitVideoJob")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNewVideoStillSendsFeishuWhenTranscriptDisabled(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	video := post{
		ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介",
		PubTS: 1797328440, Video: true, Bvid: "BV1xx", Ready: true,
		Jump: "https://www.bilibili.com/video/BV1xx",
	}
	src := &memSource{items: []post{video}, details: map[string]post{"9": video}}
	send := &memSend{}
	app := &app{
		Config: Config{Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test"},
		Store:  st, Source: src, Send: send, Now: func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Button != "点击观看" {
		t.Fatalf("%+v", send.cards)
	}
}

func TestNewVideoStillSendsFeishuWhenTranscriptUnreachable(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta("bootstrapped", "1"); err != nil {
		t.Fatal(err)
	}
	video := post{
		ID: "9", Author: "史诗级韭菜", Summary: "一条视频", Text: "一条视频\n\n简介",
		PubTS: 1797328440, Video: true, Bvid: "BV1xx", Ready: true,
		Jump: "https://www.bilibili.com/video/BV1xx",
	}
	src := &memSource{items: []post{video}, details: map[string]post{"9": video}}
	send := &memSend{}
	app := &app{
		Config: Config{
			Root: dir, Mid: 1, DisplayName: "呆咪", Interval: time.Minute, DetailRefreshEvery: time.Hour,
			Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/test", TranscriptEnabled: true,
			TranscriptTarget: "ip://127.0.0.1:1", TranscriptTimeout: 300 * time.Millisecond,
		},
		Store: st, Source: src, Send: send,
		Transcript: newTRPCTranscriptClient(Config{TranscriptTarget: "ip://127.0.0.1:1", TranscriptTimeout: 300 * time.Millisecond}),
		Now:        func() time.Time { return time.Unix(1797800000, 0) },
	}
	if err := app.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(send.cards) != 1 || send.cards[0].Title != "📢 呆咪 发布了新视频" {
		t.Fatalf("feishu blocked: %+v", send.cards)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		b, err := os.ReadFile(filepath.Join(dir, "var", "events.log"))
		if err == nil && strings.Contains(string(b), "transcript_submit_failed") {
			if strings.Contains(string(b), "secret-token") {
				t.Fatal("token leaked into events.log")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing transcript failure event: %s %v", b, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTranscriptConfigDefaultsDisabled(t *testing.T) {
	t.Setenv("TRANSCRIPT_TARGET", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscriptEnabled || cfg.TranscriptTarget != "ip://127.0.0.1:19049" || cfg.TranscriptTimeout != 15*time.Second {
		t.Fatalf("%+v", cfg)
	}
}

func TestVideoBVIDFromJumpURL(t *testing.T) {
	if got := videoBVID(post{Jump: "https://www.bilibili.com/video/BV1zz/"}); got != "BV1zz" {
		t.Fatalf("%s", got)
	}
	if got := bvidFromLink("//www.bilibili.com/video/BV1yy"); got != "BV1yy" {
		t.Fatalf("%s", got)
	}
}

type memTranscript struct {
	done chan transcriptVideoJob
	err  error
}

func (m *memTranscript) SubmitVideoJob(_ context.Context, req transcriptVideoJob) error {
	if m.done != nil {
		m.done <- req
	}
	return m.err
}

type mockCall struct {
	req  *transcriptpb.SubmitVideoJobRequest
	auth string
	rpc  string
}

type mockTranscriptService struct {
	mu      sync.Mutex
	ok      bool
	created bool
	call    mockCall
}

func (m *mockTranscriptService) snapshot() mockCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.call
}

func (m *mockTranscriptService) StartLiveJob(context.Context, *transcriptpb.StartLiveJobRequest) (*transcriptpb.JobResponse, error) {
	return &transcriptpb.JobResponse{Ok: false, Error: "unused"}, nil
}

func (m *mockTranscriptService) StopLiveJob(context.Context, *transcriptpb.StopLiveJobRequest) (*transcriptpb.JobResponse, error) {
	return &transcriptpb.JobResponse{Ok: false, Error: "unused"}, nil
}

func (m *mockTranscriptService) SubmitFileJob(context.Context, *transcriptpb.SubmitFileJobRequest) (*transcriptpb.JobResponse, error) {
	return &transcriptpb.JobResponse{Ok: false, Error: "unused"}, nil
}

func (m *mockTranscriptService) GetJob(context.Context, *transcriptpb.GetJobRequest) (*transcriptpb.JobResponse, error) {
	return &transcriptpb.JobResponse{Ok: false, Error: "unused"}, nil
}

func (m *mockTranscriptService) ListJobs(context.Context, *transcriptpb.ListJobsRequest) (*transcriptpb.ListJobsResponse, error) {
	return &transcriptpb.ListJobsResponse{Ok: false, Error: "unused"}, nil
}

func (m *mockTranscriptService) SubmitVideoJob(ctx context.Context, req *transcriptpb.SubmitVideoJobRequest) (*transcriptpb.JobResponse, error) {
	msg := codec.Message(ctx)
	auth := ""
	if md := msg.ServerMetaData(); md != nil {
		auth = string(md["authorization"])
	}
	cloned := proto.Clone(req).(*transcriptpb.SubmitVideoJobRequest)
	m.mu.Lock()
	m.call = mockCall{req: cloned, auth: auth, rpc: msg.ServerRPCName()}
	m.mu.Unlock()
	return &transcriptpb.JobResponse{Ok: m.ok, Created: m.created}, nil
}

func startMockTranscriptServer(t *testing.T, impl transcriptpb.TranscriptService) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	svc := server.New(
		server.WithServiceName(transcriptpb.TranscriptServiceName),
		server.WithProtocol("trpc"),
		server.WithNetwork("tcp"),
		server.WithAddress(addr),
		// 测试使用 go-net，避开 tnet 在 Linux -race 下的上游数据竞争。
		server.WithTransport(transport.DefaultServerTransport),
	)
	transcriptpb.RegisterTranscriptService(svc, impl)
	errCh := make(chan error, 1)
	go func() { errCh <- svc.Serve() }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("mock transcript server did not start: %v", err)
		}
		select {
		case serveErr := <-errCh:
			t.Fatalf("mock server exited: %v", serveErr)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	return addr, func() {
		_ = svc.Close(nil)
	}
}

func TestParseSpaceFeedKeepsBVID(t *testing.T) {
	video := []byte(`{"data":{"items":[{"id_str":"9","type":"DYNAMIC_TYPE_AV","modules":{"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"title":"一条视频","desc":"简介","cover":"https://i0.hdslb.com/a.jpg","duration":1821,"bvid":"BV1xx"}}}}}]}}`)
	got, err := parseSpaceFeed(video)
	if err != nil || got[0].Bvid != "BV1xx" {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestLoadConfigReadsTranscriptTargetFromEnv(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bilibili:\n  mid: 1\ntranscript:\n  enabled: true\n  target: ip://127.0.0.1:19049\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRANSCRIPT_TARGET", "ip://transcript-monitor:19049")
	t.Setenv("TRANSCRIPT_API_TOKEN", "abc")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.TranscriptEnabled || cfg.TranscriptTarget != "ip://transcript-monitor:19049" || cfg.TranscriptToken != "abc" {
		t.Fatalf("%+v", cfg)
	}
}

// newTestTRPCTranscriptClient 复用生产客户端的构造逻辑，只把传输换成 go-net。
// Linux 上 tnet 在 -race 下会报告上游自身的数据竞争；生产环境仍使用默认的 tnet。
func newTestTRPCTranscriptClient(cfg Config) *trpcTranscriptClient {
	c := newTRPCTranscriptClient(cfg)
	target := strings.TrimSpace(cfg.TranscriptTarget)
	if target == "" {
		target = defaultTranscriptTarget
	}
	opts := []client.Option{
		client.WithTarget(target),
		client.WithProtocol("trpc"),
		client.WithNetwork("tcp"),
		client.WithTimeout(c.timeout),
		client.WithServiceName(transcriptpb.TranscriptServiceName),
		client.WithTransport(transport.DefaultClientTransport),
	}
	if token := strings.TrimSpace(cfg.TranscriptToken); token != "" {
		opts = append(opts, client.WithMetaData("authorization", []byte("Bearer "+token)))
	}
	c.proxy = transcriptpb.NewTranscriptServiceClientProxy(opts...)
	return c
}
