package main

import (
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxAttachment = 192 << 10

func sha(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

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

type column struct {
	name                   string
	count, number, missing int
	min, max, sum          float64
}

func (c *column) add(value string) {
	s := strings.TrimSpace(value)
	if s == "" {
		c.missing++
		return
	}
	c.count++
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.IsInf(c.sum+n, 0) {
		return
	}
	c.number++
	if c.number == 1 || n < c.min {
		c.min = n
	}
	if c.number == 1 || n > c.max {
		c.max = n
	}
	c.sum += n
}

func analyze(name, raw string) (string, error) {
	if !utf8.ValidString(raw) || len(raw) > maxAttachment || strings.ContainsRune(raw, 0) {
		return "", errors.New("请选择不超过 192 KiB 的 UTF-8 文本")
	}
	body := strings.TrimPrefix(raw, "\ufeff")
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".csv" && ext != ".tsv" {
		lines := strings.Count(body, "\n")
		if len(body) > 0 && !strings.HasSuffix(body, "\n") {
			lines++
		}
		return fmt.Sprintf("**%s**\n\n- 行数：%d\n- 字符数：%d\n- 空白分隔的字段数：%d\n- 文件大小：%d 字节\n- SHA-256：%s",
			name, lines, utf8.RuneCountInString(body), len(strings.Fields(body)), len(raw), sha(raw)), nil
	}
	r := csv.NewReader(strings.NewReader(body))
	if ext == ".tsv" {
		r.Comma = '\t'
	}
	heading, err := r.Read()
	if err != nil || len(heading) > 128 {
		return "", errors.New("请提供包含表头、列数不超过 128 的 CSV/TSV")
	}
	cols := make([]column, len(heading))
	for i, h := range heading {
		runes := []rune(strings.Join(strings.Fields(h), " "))
		if len(runes) > 60 {
			runes = runes[:60]
		}
		cols[i].name = strings.ReplaceAll(string(runes), "|", " / ")
		if cols[i].name == "" {
			cols[i].name = fmt.Sprintf("列 %d", i+1)
		}
	}
	rows := 0
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("第 %d 条记录的分隔符、引号或列数有误", rows+1)
		}
		rows++
		for i, v := range row {
			cols[i].add(v)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %d 行数据，%d 列\n\n", name, rows, len(cols))
	b.WriteString("| 字段 | 非空 | 空值 | 合计 | 均值 | 最小值 | 最大值 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, c := range cols {
		fmt.Fprintf(&b, "| %s | %d | %d | ", c.name, c.count, c.missing)
		if c.number == c.count && c.number > 0 {
			fmt.Fprintf(&b, "%.8g | %.8g | %.8g | %.8g |\n", c.sum, c.sum/float64(c.number), c.min, c.max)
		} else {
			b.WriteString("— | — | — | — |\n")
		}
	}
	b.WriteString("\n表头不计入行数。仅统计纯数值列，空值不参与均值计算。")
	return b.String(), nil
}
