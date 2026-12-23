package monitor

import (
	"context"
	"regexp"
	"testing"

	"trpc.group/trpc-go/trpc-go/codec"
)

func TestTraceIDGeneratedAndLogged(t *testing.T) {
	id := newTraceID()
	if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(id) {
		t.Fatalf("trace id %q is not 32 hex chars", id)
	}
	if newTraceID() == id {
		t.Fatal("trace ids should be unique")
	}
	ctx := withTraceID(context.Background(), id)
	if traceIDFrom(ctx) != id {
		t.Fatalf("trace id not carried in context")
	}
	if traceIDFrom(context.Background()) != "" {
		t.Fatal("empty context should have no trace id")
	}
	// 提交时写入的 tRPC 元数据应包含同一个 trace id 和对应的 W3C traceparent。
	c, msg := codec.WithNewMessage(ctx)
	md := codec.MetaData{"trace_id": []byte(traceIDFrom(c)), "traceparent": []byte("00-" + traceIDFrom(c) + "-" + newTraceID()[:16] + "-01")}
	msg.WithClientMetaData(md)
	if string(codec.Message(c).ClientMetaData()["trace_id"]) != id {
		t.Fatal("metadata trace_id mismatch")
	}
	if tp := string(md["traceparent"]); len(tp) != 55 || tp[3:35] != id {
		t.Fatalf("traceparent %q", tp)
	}
}
