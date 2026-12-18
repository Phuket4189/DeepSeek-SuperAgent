package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// A lost acknowledgement can cause a second delivery. Reuse the exact bytes,
// but never replace a different original or read through a symlink.
func (a *agent) publish(j job) (string, string, error) {
	if j.Task <= 0 || j.InputDigest == "" || sha(j.Filetext) != j.InputDigest || utf8.RuneCountInString(j.Filetext) > 28000 {
		return "", "", errors.New("报告内容未通过输入校验或超过 28000 字符")
	}
	name := fmt.Sprintf("task-%d-%s.md", j.Task, a.identity())
	digest, err := writeDocument(a.root, name, j.Filetext)
	if err == nil {
		return j.Filetext, digest, nil
	}
	dir := filepath.Join(a.root, "outputs")
	path := filepath.Join(dir, name)
	parent, e := os.Lstat(dir)
	if e != nil || !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return "", "", err
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() != int64(len(j.Filetext)) {
		return "", "", err
	}
	file, e := os.Open(path)
	if e != nil {
		return "", "", err
	}
	defer file.Close()
	if actual, e := file.Stat(); e != nil || !os.SameFile(info, actual) {
		return "", "", err
	}
	b, e := io.ReadAll(io.LimitReader(file, info.Size()+1))
	if e != nil || string(b) != j.Filetext {
		return "", "", err
	}
	return string(b), sha(string(b)), nil
}

// Uses the same built-in paths as real work. Only synthetic CSV data is supplied.
// The server checks the numerical and digest results independently.
func (a *agent) selftest(j job) (string, string, error) {
	analysis, err := analyze("check.csv", j.Filetext)
	if err != nil {
		return "", "", err
	}
	dir, err := os.MkdirTemp(a.root, "selftest-")
	if err != nil {
		return "", "", errors.New("无法建立临时自测目录")
	}
	defer os.Remove(dir)
	outputs := filepath.Join(dir, "outputs")
	if err := os.Mkdir(outputs, 0700); err != nil {
		return "", "", errors.New("无法写入临时目录")
	}
	defer os.Remove(outputs)
	defer os.Remove(filepath.Join(outputs, "check.md"))
	digest, err := writeDocument(dir, "check.md", analysis)
	if err != nil {
		return "", "", err
	}
	result, err := json.Marshal(Object{"analysis": analysis, "source": sha(j.Filetext),
		"primes": sieve(100000), "file": digest})
	return string(result), "", err
}
