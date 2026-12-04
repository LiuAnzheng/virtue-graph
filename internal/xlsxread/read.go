package xlsxread

import (
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

type ThemeRow struct {
	Seq         string   // 编号
	Name        string   // 规范名称
	Aliases     []string // 别名
	ParentName  string   // 上位主题
	SourceDoc   string   // 出处文件
	SourceQuote string   // 出处原句
}

func ReadThemeRows(path string) ([]ThemeRow, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("打开 xlsx 失败: %w", err)
	}
	defer f.Close()

	rows, err := f.GetRows(f.GetSheetName(0))
	if err != nil {
		return nil, fmt.Errorf("读取工作表失败: %w", err)
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("工作表没有数据行")
	}

	header := pad(rows[0], 6)
	for i, want := range []string{"编号", "规范名称", "别名", "上位主题", "出处文件", "出处原句"} {
		if strings.TrimSpace(header[i]) != want {
			return nil, fmt.Errorf("第 %d 列表头为 %q, 期望 %q: 请确认这是主题词表", i+1, header[i], want)
		}
	}

	var out []ThemeRow
	roots := 0
	for i, row := range rows[1:] {
		c := pad(row, 6)

		allEmpty := true
		for _, v := range c {
			if strings.TrimSpace(v) != "" {
				allEmpty = false
				break
			}
		}
		if allEmpty {
			continue
		}

		name := strings.TrimSpace(c[1])
		if name == "" {
			return nil, fmt.Errorf("第 %d 行规范名称为空：每行必须有规范名", i+2)
		}
		parent := strings.TrimSpace(c[3])
		if parent == "" {
			roots++
		}

		out = append(out, ThemeRow{
			Seq:         strings.TrimSpace(c[0]),
			Name:        name,
			Aliases:     splitAliases(c[2]),
			ParentName:  parent,
			SourceDoc:   strings.TrimSpace(c[4]),
			SourceQuote: strings.TrimSpace(c[5]),
		})
	}

	if roots > 1 {
		var rootNames []string
		for _, r := range out {
			if r.ParentName == "" {
				rootNames = append(rootNames, r.Name)
			}
		}
		return nil, fmt.Errorf("上位主题为空的有 %d 行(%s): 只能有一个根节点", roots, strings.Join(rootNames, "、"))
	}

	nameSet := make(map[string]bool, len(out))
	for _, r := range out {
		nameSet[r.Name] = true
	}
	for _, r := range out {
		if r.ParentName != "" && !nameSet[r.ParentName] {
			return nil, fmt.Errorf("行 %q 的上位主题 %q 在表中不存在: 请检查是否为错别字", r.Name, r.ParentName)
		}
	}
	return out, nil
}

func splitAliases(s string) []string {
	var out []string
	for _, a := range strings.Split(s, "/") {
		a = strings.TrimSpace(a)
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

func pad(row []string, n int) []string {
	out := make([]string, n)
	copy(out, row)
	return out
}
