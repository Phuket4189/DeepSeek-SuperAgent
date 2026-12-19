package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"superagent.local/demo/pkg/filetools"
)

const maxAttachment = filetools.MaxAttachment

func sha(s string) string                      { return filetools.SHA(s) }
func analyze(name, raw string) (string, error) { return filetools.Analyze(name, raw) }

func writeDocument(root, name, body string) (string, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || !strings.HasSuffix(name, ".md") {
		return "", errors.New("无效的文档名")
	}
	dir := filepath.Join(root, "outputs")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("无法访问专用输出目录")
	}
	path := filepath.Join(dir, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", errors.New("同名文件已存在，已保留原件")
		}
		return "", errors.New("创建文档失败，请检查工作盘")
	}
	_, err = io.WriteString(file, body)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return "", errors.New("文档写入未完成")
	}
	bytes, err := os.ReadFile(path)
	digest := sha(string(bytes))
	if err != nil || digest != sha(body) {
		return "", errors.New("文件回读校验失败")
	}
	return digest, nil
}
