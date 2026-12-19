// Package wire carries the single-core trial protocol. New operational
// messages require explicit schema agreement, never a silent fallback.
package wire

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	Major      = 1
	FrameLimit = 256 << 10
	InputLimit = 96 << 10
	MaxMembers = 12
	FixedEpoch = 1
)

// Known rejects unknown instructions even inside an otherwise valid command.
// Never interpret an unknown oneof as a heartbeat or an authorization.
func Known(m proto.Message) bool {
	return m != nil && proto.Size(m) <= FrameLimit && known(m.ProtoReflect())
}
func known(m protoreflect.Message) bool {
	if !m.IsValid() || len(m.GetUnknown()) != 0 {
		return false
	}
	ok := true
	m.Range(func(d protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if d.Message() == nil {
			return true
		}
		if d.IsMap() {
			ok = false
			return false
		}
		if !d.IsList() {
			ok = known(v.Message())
			return ok
		}
		l := v.List()
		for i := 0; i < l.Len(); i++ {
			if !known(l.Get(i).Message()) {
				ok = false
				return false
			}
		}
		return true
	})
	return ok
}
