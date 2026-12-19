// Package filetools calculates bounded, local statistics without opening a file.
package filetools

import (
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxAttachment = 192 << 10

func SHA(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

type Column struct {
	Name                   string
	Count, Number, Missing int
	Min, Max, Sum          float64
}

func (c *Column) Add(value string) {
	s := strings.TrimSpace(value)
	if s == "" {
		c.Missing++
		return
	}
	c.Count++
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.IsInf(c.Sum+n, 0) {
		return
	}
	c.Number++
	if c.Number == 1 || n < c.Min {
		c.Min = n
	}
	if c.Number == 1 || n > c.Max {
		c.Max = n
	}
	c.Sum += n
}

func Analyze(name, raw string) (string, error) {
	if !utf8.ValidString(raw) || len(raw) > MaxAttachment || strings.ContainsRune(raw, 0) {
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
			name, lines, utf8.RuneCountInString(body), len(strings.Fields(body)), len(raw), SHA(raw)), nil
	}
	r := csv.NewReader(strings.NewReader(body))
	if ext == ".tsv" {
		r.Comma = '\t'
	}
	heading, err := r.Read()
	if err != nil || len(heading) > 128 {
		return "", errors.New("请提供包含表头、列数不超过 128 的 CSV/TSV")
	}
	cols := make([]Column, len(heading))
	for i, h := range heading {
		runes := []rune(strings.Join(strings.Fields(h), " "))
		if len(runes) > 60 {
			runes = runes[:60]
		}
		cols[i].Name = strings.ReplaceAll(string(runes), "|", " / ")
		if cols[i].Name == "" {
			cols[i].Name = fmt.Sprintf("列 %d", i+1)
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
			cols[i].Add(v)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %d 行数据，%d 列\n\n", name, rows, len(cols))
	b.WriteString("| 字段 | 非空 | 空值 | 合计 | 均值 | 最小值 | 最大值 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, c := range cols {
		fmt.Fprintf(&b, "| %s | %d | %d | ", c.Name, c.Count, c.Missing)
		if c.Number == c.Count && c.Number > 0 {
			fmt.Fprintf(&b, "%.8g | %.8g | %.8g | %.8g |\n", c.Sum, c.Sum/float64(c.Number), c.Min, c.Max)
		} else {
			b.WriteString("— | — | — | — |\n")
		}
	}
	b.WriteString("\n表头不计入行数。仅统计纯数值列，空值不参与均值计算。")
	return b.String(), nil
}
