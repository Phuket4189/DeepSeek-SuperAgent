package snapshot

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// Packets can be carried by an authenticated channel. They never contain a
// target path, executable instruction, secret key or merge authorization.
// The receiver must pin both scope and expected manifest through that channel.
const packetHeader = "PHUKET-SNAPSHOT-1\n"

func writePart(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err != nil {
		return err
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	return nil
}
func count(w io.Writer, n int) error {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(n))
	return writePart(w, b[:])
}
func size(r io.Reader, limit int) (int, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, ErrIncomplete
	}
	n := binary.BigEndian.Uint32(b[:])
	if n > uint32(limit) {
		return 0, ErrLarge
	}
	return int(n), nil
}

// Send permits only blocks belonging to the pinned manifest. A nil list
// sends everything; an explicitly empty list sends only the manifest.
func (s *Store) Send(ctx context.Context, id string, missing []string, out io.Writer) (Progress, error) {
	m, err := s.manifest(id)
	if err != nil {
		return Progress{}, err
	}
	ids := pieces(m)
	p := Progress{Manifest: id, Total: len(ids)}
	allowed := make(map[string]bool, len(ids))
	for _, k := range ids {
		allowed[k] = true
	}
	if missing == nil {
		missing = ids
	}
	for _, k := range missing {
		if !allowed[k] {
			return p, ErrScope
		}
		delete(allowed, k)
	}
	if err = ctx.Err(); err != nil {
		return p, err
	}
	if err = writePart(out, []byte(packetHeader)); err != nil {
		return p, err
	}
	raw := encode(m)
	if err = count(out, len(raw)); err != nil {
		return p, err
	}
	if err = writePart(out, raw); err != nil {
		return p, err
	}
	if err = count(out, len(missing)); err != nil {
		return p, err
	}
	for _, k := range missing {
		if err = ctx.Err(); err != nil {
			return p, err
		}
		b, err := s.read(false, k)
		if err != nil {
			return p, err
		}
		if err = writePart(out, []byte(k)); err != nil {
			return p, err
		}
		if err = count(out, len(b)); err != nil {
			return p, err
		}
		if err = writePart(out, b); err != nil {
			return p, err
		}
		p.Sent++
		p.Bytes += int64(len(b))
	}
	// Completion requires a separate verified receiver acknowledgement.
	return p, nil
}

// Delta compares against a known previous version. A receiver with partial
// or older data can always request its actual missing digests afterwards.
func (s *Store) Delta(id, previous string) ([]string, error) {
	next, err := s.manifest(id)
	if err != nil {
		return nil, err
	}
	base, err := s.manifest(previous)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, k := range pieces(base) {
		known[k] = true
	}
	send := []string{}
	for _, k := range pieces(next) {
		if !known[k] {
			send = append(send, k)
		}
	}
	return send, nil
}
func (s *Store) readHeader(expected string, in io.Reader) (Manifest, error) {
	if !digestRE.MatchString(expected) {
		return Manifest{}, ErrCorrupt
	}
	h := make([]byte, len(packetHeader))
	if _, err := io.ReadFull(in, h); err != nil {
		return Manifest{}, ErrIncomplete
	}
	if string(h) != packetHeader {
		return Manifest{}, ErrCorrupt
	}
	n, err := size(in, MaxManifest)
	if err != nil {
		return Manifest{}, err
	}
	b := make([]byte, n)
	if _, err = io.ReadFull(in, b); err != nil {
		return Manifest{}, ErrIncomplete
	}
	var m Manifest
	if hash(b) != expected || json.Unmarshal(b, &m) != nil || !bytes.Equal(b, encode(m)) {
		return Manifest{}, ErrCorrupt
	}
	if m.Scope != s.scope {
		return Manifest{}, ErrScope
	}
	if err = m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}
func (s *Store) Receive(ctx context.Context, expected string, in io.Reader) (Progress, error) {
	m, err := s.readHeader(expected, in)
	if err != nil {
		return Progress{}, err
	}
	p, err := s.Inspect(ctx, m)
	if err != nil {
		return p, err
	}
	need := map[string]bool{}
	for _, id := range p.Missing {
		need[id] = true
	}
	// Return a usable missing set even after a short or interrupted stream.
	result := func(err error) (Progress, error) {
		p.Missing = nil
		for _, id := range pieces(m) {
			if need[id] {
				p.Missing = append(p.Missing, id)
			}
		}
		return p, err
	}
	sizes := map[string]int{}
	for _, f := range m.Files {
		for i, id := range f.Chunks {
			sizes[id] = int(min(int64(BlockSize), f.Size-int64(i)*BlockSize))
		}
	}
	blocks, err := size(in, len(sizes))
	if err != nil {
		return p, err
	}
	for i := 0; i < blocks; i++ {
		if err = ctx.Err(); err != nil {
			return result(err)
		}
		var key [64]byte
		if _, err = io.ReadFull(in, key[:]); err != nil {
			return result(ErrIncomplete)
		}
		id := string(key[:])
		length, ok := sizes[id]
		if !ok {
			return result(ErrScope)
		}
		delete(sizes, id)
		n, err := size(in, BlockSize)
		if err != nil {
			return result(err)
		}
		if n != length {
			return result(ErrCorrupt)
		}
		data := make([]byte, n)
		if _, err = io.ReadFull(in, data); err != nil {
			return result(ErrIncomplete)
		}
		if hash(data) != id {
			return result(ErrCorrupt)
		}
		if need[id] {
			if err = s.write(false, id, data); err != nil {
				return result(err)
			}
			delete(need, id)
			p.Sent++
			p.Bytes += int64(n)
		}
	}
	var trailing [1]byte
	if n, err := in.Read(trailing[:]); n != 0 || !errors.Is(err, io.EOF) {
		return result(ErrCorrupt)
	}
	if len(need) > 0 {
		return result(ErrIncomplete)
	}
	if err = s.publish(ctx, m); err != nil {
		return result(err)
	}
	p.Complete = true
	return result(nil)
}

// InspectPacket reads the manifest only, without trusting the sender to
// declare what the receiver already has. Useful for resumed transfers.
func (s *Store) InspectPacket(ctx context.Context, expected string, in io.Reader) (Progress, error) {
	m, err := s.readHeader(expected, in)
	if err != nil {
		return Progress{}, err
	}
	return s.Inspect(ctx, m)
}
