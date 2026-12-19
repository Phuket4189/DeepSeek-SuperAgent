package task

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"superagent.local/demo/pkg/filetools"
)

// Recompute the displayed totals without filetools.Column. Use compensated
// summation to surface severe cancellation in the single-pass tool.
type checkColumn struct {
	count, numeric  int
	sum, correction float64
}

func (c *checkColumn) add(cell string) {
	cell = strings.TrimSpace(cell)
	if cell == "" {
		return
	}
	c.count++
	v, err := strconv.ParseFloat(cell, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	c.numeric++
	next := c.sum + v
	if math.Abs(c.sum) >= math.Abs(v) {
		c.correction += (c.sum - next) + v
	} else {
		c.correction += (v - next) + c.sum
	}
	c.sum = next
}

func (c checkColumn) matches(row string, rows int) bool {
	parts := strings.Split(row, "|")
	if len(parts) != 9 || strings.TrimSpace(parts[2]) != strconv.Itoa(c.count) || strings.TrimSpace(parts[3]) != strconv.Itoa(rows-c.count) {
		return false
	}
	reported := strings.TrimSpace(parts[4])
	if c.numeric != c.count || c.count == 0 {
		return reported == "—"
	}
	corrected := c.sum + c.correction
	if math.IsNaN(corrected) || math.IsInf(corrected, 0) {
		return false
	}
	if reported == strconv.FormatFloat(corrected, 'g', 8, 64) {
		return true
	}
	// Permit insignificant floating point noise near zero, never converting
	// an absent total into a zero.
	v, err := strconv.ParseFloat(reported, 64)
	return err == nil && math.Abs(v) < 1e-8 && math.Abs(v-corrected) <= 1e-14
}

func (t Task) verifyTable(raw, ext string) error {
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(raw, "\ufeff")))
	if ext == ".tsv" {
		r.Comma = '\t'
	}
	header, err := r.Read()
	if err != nil || len(header) > 128 {
		return errors.New("读取表头失败")
	}
	columns := make([]checkColumn, len(header))
	rows := 0
	for {
		values, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(values) != len(header) {
			return errors.New("列数校验失败")
		}
		for i, cell := range values {
			columns[i].add(cell)
		}
		rows++
	}
	if !strings.HasPrefix(t.Facts, fmt.Sprintf("**%s** · %d 行数据，%d 列\n", t.Name, rows, len(header))) {
		return errors.New("复算行列数不一致")
	}
	lines := strings.Split(t.Facts, "\n")
	for i, c := range columns {
		if len(lines) <= 4+i || !c.matches(lines[4+i], rows) {
			return fmt.Errorf("第 %d 列的计数或合计复算不一致，请核对数值精度", i+1)
		}
	}
	return nil
}

// CheckEvidence runs before exposing statistics to a model and before review.
func (t Task) CheckEvidence(raw string) error {
	if err := t.CheckInput(raw); err != nil {
		return err
	}
	if t.Mode != "analyze" {
		if t.Facts != "" {
			return errors.New("该任务不允许附加统计内容")
		}
		return nil
	}
	ext := strings.ToLower(filepath.Ext(t.Name))
	if ext == ".csv" || ext == ".tsv" {
		if err := t.verifyTable(raw, ext); err != nil {
			return err
		}
	} else if !strings.Contains(t.Facts, t.Input) {
		return errors.New("文本统计缺少摘要")
	}
	fresh, err := filetools.Analyze(t.Name, raw)
	if err != nil || fresh != t.Facts || Sensitive(t.Facts) {
		return errors.New("统计依据与输入不一致或包含疑似凭据")
	}
	return nil
}

// Verify checks the snapshot, evidence and artifact bytes, not model semantics.
func (t Task) Verify(raw string) error {
	if err := t.CheckEvidence(raw); err != nil {
		return err
	}
	if t.Draft == "" || t.Digest != SHA(t.Draft) || Sensitive(t.Draft) {
		return errors.New("草稿完整性校验失败")
	}
	if t.Name != "" && !strings.HasSuffix(t.Draft, "SHA-256 `"+t.Input+"`\n") {
		return errors.New("草稿缺少输入摘要")
	}
	if t.Mode == "analyze" && !strings.Contains(t.Draft, t.Facts+"\n\n## 输入校验\n") {
		return errors.New("缺少工具证据")
	}
	return nil
}
