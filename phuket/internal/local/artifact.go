package local

import (
	"errors"
	"io"
	"os"
	"regexp"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

var idFormat = regexp.MustCompile(`^[a-f0-9]{32}$`)
var ErrChanged = errors.New("成果文件已变更，保留原文件，未覆盖")

func filename(t task.Task) string { return "report-" + t.ID + ".md" }

func (s *Store) read(t task.Task) (string, error) {
	if !idFormat.MatchString(t.ID) {
		return "", ErrChanged
	}
	name := filename(t)
	info, err := s.outputs.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(t.Draft)) {
		return "", ErrChanged
	}
	f, err := s.outputs.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", ErrChanged
	}
	b, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || task.SHA(string(b)) != t.Digest {
		return "", ErrChanged
	}
	return string(b), nil
}

// Publish requires a durable writing intent. Linking an fsynced temporary
// file is exclusive: an existing destination is never replaced. On replay a
// file matching the approved digest is evidence, not a second delivery.
func (s *Store) Publish(t task.Task) (string, error) {
	current, err := s.Get(t.ID)
	if err != nil {
		return "", err
	}
	if !idFormat.MatchString(t.ID) || current.State != "writing" || current.Revision != t.Revision ||
		current.Digest != t.Digest || task.SHA(t.Draft) != t.Digest || t.Draft == "" {
		return "", ErrConflict
	}
	name := filename(t)
	if _, err = s.read(t); err == nil {
		return name, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	temp := ".pending-" + task.ID()
	f, err := s.outputs.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer s.outputs.Remove(temp)
	_, err = io.WriteString(f, t.Draft)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return "", err
	}
	if err = s.outputs.Link(temp, name); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	_, err = s.read(t)
	if err != nil {
		return "", err
	}
	return name, nil
}
func (s *Store) Download(id string) (string, string, error) {
	t, err := s.Get(id)
	if err != nil {
		return "", "", err
	}
	if t.State != "done" || t.Output != filename(t) {
		return "", "", ErrConflict
	}
	data, err := s.read(t)
	return t.Output, data, err
}
