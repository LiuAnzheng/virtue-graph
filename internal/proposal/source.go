package proposal

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalidSource = errors.New("出处不完整或格式不正确")

var pageNumber = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
var pageDashes = strings.NewReplacer("–", "-", "—", "-")

func (p *CaseProposal) ValidateSource() error {
	doc, page, link := strings.TrimSpace(p.SourceDoc), strings.TrimSpace(p.SourcePage), strings.TrimSpace(p.SourceURL)
	if utf8.RuneCountInString(doc) > 512 || utf8.RuneCountInString(page) > 64 || utf8.RuneCountInString(link) > 1024 {
		return fmt.Errorf("%w：书名、页码、链接分别最多 512、64、1024 个字符", ErrInvalidSource)
	}
	if link != "" && sourceURLKey(link) == "" {
		return fmt.Errorf("%w：请填写完整的 HTTP(S) 原文链接", ErrInvalidSource)
	}
	if page != "" && (doc == "" || pageKey(page) == "") {
		return fmt.Errorf("%w：页码须配合书名，使用正整数或递增范围（如 12、12–14）", ErrInvalidSource)
	}
	if link == "" && page == "" {
		return fmt.Errorf("%w：请填写书名和页码，或原文链接", ErrInvalidSource)
	}
	return nil
}

func pageKey(page string) string {
	left, right, span := strings.Cut(pageDashes.Replace(page), "-")
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	if !pageNumber.MatchString(left) {
		return ""
	}
	if !span {
		return left
	}
	if !pageNumber.MatchString(right) {
		return ""
	}
	start, _ := strconv.Atoi(left)
	end, _ := strconv.Atoi(right)
	if start >= end {
		return ""
	}
	return left + "-" + right
}

func sourceURLKey(link string) string {
	if strings.IndexFunc(link, func(r rune) bool { return r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(u.Hostname())
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return ""
		}
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return ""
		}
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "http" {
		u.Host = strings.TrimSuffix(u.Host, ":80")
	} else {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

func (p *CaseProposal) SharesSource(other *CaseProposal) bool {
	if key := sourceURLKey(strings.TrimSpace(p.SourceURL)); key != "" && key == sourceURLKey(strings.TrimSpace(other.SourceURL)) {
		return true
	}
	page := pageKey(p.SourcePage)
	return page != "" && page == pageKey(other.SourcePage) && strings.TrimSpace(p.SourceDoc) == strings.TrimSpace(other.SourceDoc)
}

func CompactSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
