package home

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

var (
	reInlineCode = regexp.MustCompile("`([^`]+)`")
	reLink       = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	reBold       = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reItalic     = regexp.MustCompile(`\*([^*]+)\*`)
)

// renderMarkdown 将受控的 Markdown 文本转为安全 HTML，适合个人博客技术文章渲染。
func renderMarkdown(src string) template.HTML {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out strings.Builder

	var (
		inCode    bool
		codeLang  string
		codeBuf   strings.Builder
		inUL      bool
		inOL      bool
		inQuote   bool
		inTable   bool
		tableRows [][]string
		paraLines []string
	)

	flushPara := func() {
		if len(paraLines) == 0 {
			return
		}
		out.WriteString("<p>")
		out.WriteString(renderInline(strings.Join(paraLines, " ")))
		out.WriteString("</p>\n")
		paraLines = nil
	}
	closeLists := func() {
		if inUL {
			out.WriteString("</ul>\n")
			inUL = false
		}
		if inOL {
			out.WriteString("</ol>\n")
			inOL = false
		}
	}
	closeQuote := func() {
		if inQuote {
			out.WriteString("</blockquote>\n")
			inQuote = false
		}
	}
	flushTable := func() {
		if !inTable || len(tableRows) == 0 {
			inTable = false
			tableRows = nil
			return
		}
		out.WriteString("<div class=\"table-wrap\"><table>\n<thead><tr>")
		for _, cell := range tableRows[0] {
			out.WriteString("<th>" + renderInline(cell) + "</th>")
		}
		out.WriteString("</tr></thead>\n<tbody>\n")
		for i := 1; i < len(tableRows); i++ {
			out.WriteString("<tr>")
			for _, cell := range tableRows[i] {
				out.WriteString("<td>" + renderInline(cell) + "</td>")
			}
			out.WriteString("</tr>\n")
		}
		out.WriteString("</tbody></table></div>\n")
		inTable = false
		tableRows = nil
	}

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)

		if strings.HasPrefix(trimmed, "```") {
			flushPara()
			closeLists()
			closeQuote()
			flushTable()
			if !inCode {
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				codeBuf.Reset()
			} else {
				langAttr := ""
				if codeLang != "" {
					langAttr = ` data-lang="` + html.EscapeString(codeLang) + `"`
				}
				out.WriteString("<pre" + langAttr + "><code>")
				out.WriteString(html.EscapeString(strings.TrimRight(codeBuf.String(), "\n")))
				out.WriteString("</code></pre>\n")
				inCode = false
				codeLang = ""
			}
			continue
		}
		if inCode {
			codeBuf.WriteString(raw)
			codeBuf.WriteByte('\n')
			continue
		}

		if trimmed == "" {
			flushPara()
			closeLists()
			closeQuote()
			flushTable()
			continue
		}

		// 表格行：| a | b |
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") && strings.Count(trimmed, "|") >= 2 {
			flushPara()
			closeLists()
			closeQuote()
			cells := splitTableRow(trimmed)
			if isSeparatorRow(cells) {
				inTable = true
				continue
			}
			inTable = true
			tableRows = append(tableRows, cells)
			continue
		} else if inTable {
			flushTable()
		}

		// 分割线
		if trimmed == "---" || trimmed == "***" {
			flushPara()
			closeLists()
			closeQuote()
			out.WriteString("<hr />\n")
			continue
		}

		// 标题
		if level, text, ok := parseHeading(trimmed); ok {
			flushPara()
			closeLists()
			closeQuote()
			tag := "h" + string(rune('0'+level))
			out.WriteString("<" + tag + ">" + renderInline(text) + "</" + tag + ">\n")
			continue
		}

		// 引用块
		if strings.HasPrefix(trimmed, ">") {
			flushPara()
			closeLists()
			if !inQuote {
				out.WriteString("<blockquote>")
				inQuote = true
			}
			q := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			out.WriteString("<p>" + renderInline(q) + "</p>")
			continue
		} else if inQuote {
			closeQuote()
		}

		// 无序列表
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			flushPara()
			if inOL {
				out.WriteString("</ol>\n")
				inOL = false
			}
			if !inUL {
				out.WriteString("<ul>\n")
				inUL = true
			}
			out.WriteString("<li>" + renderInline(strings.TrimSpace(trimmed[2:])) + "</li>\n")
			continue
		}

		// 有序列表
		if item, ok := parseOrderedItem(trimmed); ok {
			flushPara()
			if inUL {
				out.WriteString("</ul>\n")
				inUL = false
			}
			if !inOL {
				out.WriteString("<ol>\n")
				inOL = true
			}
			out.WriteString("<li>" + renderInline(item) + "</li>\n")
			continue
		}

		closeLists()
		paraLines = append(paraLines, trimmed)
	}

	flushPara()
	closeLists()
	closeQuote()
	flushTable()
	if inCode {
		out.WriteString("<pre><code>" + html.EscapeString(codeBuf.String()) + "</code></pre>\n")
	}

	return template.HTML(out.String())
}

func parseHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level < 1 || level > 4 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(line[level+1:]), true
}

func parseOrderedItem(line string) (string, bool) {
	dot := strings.Index(line, ". ")
	if dot <= 0 || dot > 3 {
		return "", false
	}
	for i := 0; i < dot; i++ {
		if line[i] < '0' || line[i] > '9' {
			return "", false
		}
	}
	return strings.TrimSpace(line[dot+2:]), true
}

func splitTableRow(line string) []string {
	inner := strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	parts := strings.Split(inner, "|")
	cells := make([]string, 0, len(parts))
	for _, p := range parts {
		cells = append(cells, strings.TrimSpace(p))
	}
	return cells
}

func isSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		cleaned := strings.Trim(c, ":- ")
		if cleaned != "" || !strings.Contains(c, "-") {
			return false
		}
	}
	return true
}

func renderInline(s string) string {
	// 先提取行内代码占位，防止代码里的 * 或 [] 被二次替换
	var codes []string
	protected := reInlineCode.ReplaceAllStringFunc(s, func(match string) string {
		inner := match[1 : len(match)-1]
		idx := len(codes)
		codes = append(codes, "<code>"+html.EscapeString(inner)+"</code>")
		return "\x00CODE" + string(rune('A'+idx)) + "\x00"
	})

	escaped := html.EscapeString(protected)

	escaped = reLink.ReplaceAllStringFunc(escaped, func(match string) string {
		sub := reLink.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		label := sub[1]
		href := html.UnescapeString(sub[2])
		if !isSafeURL(href) {
			return label
		}
		target := ""
		if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
			target = ` target="_blank" rel="noopener noreferrer"`
		}
		return `<a href="` + html.EscapeString(href) + `"` + target + `>` + label + `</a>`
	})

	escaped = reBold.ReplaceAllString(escaped, "<strong>$1</strong>")
	escaped = reItalic.ReplaceAllString(escaped, "<em>$1</em>")

	for i, codeHTML := range codes {
		token := "\x00CODE" + string(rune('A'+i)) + "\x00"
		escaped = strings.ReplaceAll(escaped, token, codeHTML)
	}
	return escaped
}

func isSafeURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(u, "/") ||
		strings.HasPrefix(u, "#") ||
		strings.HasPrefix(u, "http://") ||
		strings.HasPrefix(u, "https://")
}
