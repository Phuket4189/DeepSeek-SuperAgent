package wire

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestTypedBoundary(t *testing.T) {
	v := &Request{Major: Major, Operation: &Request_Submit{Submit: &Submit{Task: "job", Input: &Input{Body: make([]byte, InputLimit)}}}}
	b, err := proto.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	got := new(Request)
	if err = proto.Unmarshal(b, got); err != nil || !Known(got) || !proto.Equal(v, got) {
		t.Fatal("roundtrip")
	}
	got.GetSubmit().Input.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 51, protowire.VarintType), 1))
	if Known(got) {
		t.Fatal("unknown operation accepted")
	}
	got.GetSubmit().Input = &Input{Body: make([]byte, FrameLimit)}
	if Known(got) {
		t.Fatal("oversized control accepted")
	}
}
