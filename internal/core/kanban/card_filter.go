package kanban

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	// maxFilterLen 筛选字符串的最大字符数。
	maxFilterLen = 500
	// maxFilterTerms 一次筛选最多包含多少个词，防止恶意构造超长条件拖慢列表接口。
	maxFilterTerms = 30
)

// testFunc 判断一个任务是否满足某个筛选词。ix 提供列、依赖和当前时间这些判断所需的上下文。
type testFunc func(card *Card, ix *boardIndex) bool

// filterTerm 是一个解析好的筛选词。negate 为真表示取反，也就是词前面加了减号。
type filterTerm struct {
	negate bool
	test   testFunc
}

// filter 是解析好的筛选条件：所有词都满足才算命中。没有任何词时命中全部任务。
type filter struct {
	terms []filterTerm
}

// match 判断一个任务是否命中筛选条件。
func (f *filter) match(card *Card, ix *boardIndex) bool {
	for _, t := range f.terms {
		if t.test(card, ix) == t.negate {
			return false
		}
	}
	return true
}

// rawTerm 是从筛选字符串里切出来的一个词，还没有解析含义。
type rawTerm struct {
	text    string
	negate  bool // 词以没加引号的减号开头
	literal bool // 词以引号开头：当作普通文字，不解析 tag: 这样的前缀
}

// termBuilders 是各种前缀对应的解析函数。词里冒号前面的部分不区分大小写地查这张表。
var termBuilders = map[string]func(text, value string) (testFunc, error){
	"tag": buildTag, "col": buildColumn, "column": buildColumn, "key": buildKey,
	"title": buildTitle, "desc": buildDesc, "priority": buildPriority, "claimed": buildClaimed,
	"is": buildIs, "has": buildHas, "no": buildNo,
	"due": buildDue, "created": buildCreated, "updated": buildUpdated,
}

// parseFilter 把筛选字符串解析成筛选条件，语法见 kanban.card.go.md 的"筛选语法"。
// 任务搜索使用 buildSearchTerm，自动化规则使用 buildTerm，避免改变已有规则的匹配语义。
// 空字符串得到命中全部任务的条件；字符串太长、词太多、前缀或值不认识、引号没有闭合都返回 ErrInvalidInput，
// 错误里写出出错的那个词，让人和 agent 都知道该改哪里。
func parseFilter(q string, build func(rawTerm) (testFunc, error)) (*filter, error) {
	if err := checkText("筛选条件", q, 0, maxFilterLen); err != nil {
		return nil, err
	}
	raws, err := splitTerms(q)
	if err != nil {
		return nil, err
	}
	if len(raws) > maxFilterTerms {
		return nil, invalidf("筛选条件最多包含 %d 个词", maxFilterTerms)
	}
	f := &filter{terms: make([]filterTerm, 0, len(raws))}
	for _, raw := range raws {
		test, err := build(raw)
		if err != nil {
			return nil, err
		}
		f.terms = append(f.terms, filterTerm{negate: raw.negate, test: test})
	}
	return f, nil
}

// termScanner 是切词时的状态：逐个字符读入，空白处断开，双引号包起来的空白不断开。
type termScanner struct {
	terms   []rawTerm
	cur     []rune
	inQuote bool
	started bool // 当前词已经读到了第一个字符
	negate  bool
	literal bool
}

// flush 结束当前词。没有内容的词（比如单独一个减号或者一对空引号）直接丢弃。
func (s *termScanner) flush() {
	if len(s.cur) > 0 {
		s.terms = append(s.terms, rawTerm{text: string(s.cur), negate: s.negate, literal: s.literal})
	}
	s.cur, s.started, s.negate, s.literal = s.cur[:0], false, false, false
}

// feed 读入一个字符。
func (s *termScanner) feed(r rune) {
	switch {
	case r == '"':
		if !s.started {
			s.started, s.literal = true, true
		}
		s.inQuote = !s.inQuote
	case unicode.IsSpace(r) && !s.inQuote:
		s.flush()
	case !s.started && r == '-':
		s.started, s.negate = true, true
	default:
		s.started = true
		s.cur = append(s.cur, r)
	}
}

// splitTerms 按空白把筛选字符串切成词，双引号里的内容算同一个词，引号本身不保留。
// 引号没有闭合时返回 ErrInvalidInput。
func splitTerms(q string) ([]rawTerm, error) {
	s := &termScanner{}
	for _, r := range q {
		s.feed(r)
	}
	if s.inQuote {
		return nil, badTerm(string(s.cur), "的双引号没有闭合")
	}
	s.flush()
	return s.terms, nil
}

// anyOfKeys 是取值可以用竖线写成"多选一"的前缀，例如 tag:bug|ui 表示带 bug 或者 ui 标签。
// title、desc 和日期类的前缀不在其中：它们的取值是自由文字或日期，竖线按原样处理。
var anyOfKeys = map[string]bool{
	"tag": true, "col": true, "column": true, "key": true, "priority": true,
	"claimed": true, "is": true, "has": true, "no": true,
}

// buildTerm 解析一个词：整个词加了引号、或者冒号前面不是一个英文单词时当作普通文字，
// 否则冒号前面必须是认识的前缀。
func buildTerm(raw rawTerm) (testFunc, error) {
	key, value, found := strings.Cut(raw.text, ":")
	if raw.literal || !found || !isWord(key) {
		return textTerm(raw.text), nil
	}
	lowerKey := strings.ToLower(key)
	build, ok := termBuilders[lowerKey]
	if !ok {
		return nil, badTerm(raw.text, "的前缀 "+key+" 无法识别；想搜索包含冒号的文字，请用双引号把它括起来")
	}
	if value == "" {
		return nil, badTerm(raw.text, "的值不能为空")
	}
	if !anyOfKeys[lowerKey] {
		return build(raw.text, value)
	}
	return buildAnyOf(raw.text, value, build)
}

// buildSearchTerm 让 #164 和 164 精确匹配任务编号，同时在标题、描述和标签中搜索数字文本。
// 只改变整词为数字的搜索；其他关键词、字段筛选及自动化规则沿用原来的逻辑。
func buildSearchTerm(raw rawTerm) (testFunc, error) {
	digits := strings.TrimPrefix(raw.text, "#")
	if digits == "" || strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return buildTerm(raw)
	}
	number, err := strconv.ParseInt(digits, 10, 64)
	validNumber := err == nil && number > 0
	return func(c *Card, ix *boardIndex) bool {
		return (validNumber && c.Number == number) || containsCardText(c, ix, digits)
	}, nil
}

// buildAnyOf 解析用竖线隔开的多个取值：每个取值各自按前缀的规则解析，命中任意一个就算命中。
// 竖线前后都必须有内容；只有一个取值时和不写竖线完全一样。取值的个数受整个筛选字符串的长度上限约束。
func buildAnyOf(text, value string, build func(text, value string) (testFunc, error)) (testFunc, error) {
	parts := strings.Split(value, "|")
	tests := make([]testFunc, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, badTerm(text, "的取值不能为空，竖线前后都要有内容")
		}
		test, err := build(text, part)
		if err != nil {
			return nil, err
		}
		tests = append(tests, test)
	}
	if len(tests) == 1 {
		return tests[0], nil
	}
	return func(c *Card, ix *boardIndex) bool {
		return slices.ContainsFunc(tests, func(t testFunc) bool { return t(c, ix) })
	}, nil
}

// badTerm 生成"某个筛选词有问题"的错误，开头固定写出出错的词。
func badTerm(text, why string) error {
	return invalidf("筛选词 %s %s", text, why)
}

// isWord 判断 s 是不是非空的纯英文字母，用来区分 tag:xxx 这样的前缀和 12:30、:) 这样含冒号的普通文字。
func isWord(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') }) < 0
}

// containsFold 判断 s 是否包含 lowerNeedle，不区分大小写。lowerNeedle 必须已经是小写。
func containsFold(s, lowerNeedle string) bool {
	return strings.Contains(strings.ToLower(s), lowerNeedle)
}

// textTerm 普通文字：标题、描述、编号、标签里任何一处包含它就算命中，不区分大小写。
func textTerm(needle string) testFunc {
	needle = strings.ToLower(needle)
	return func(c *Card, ix *boardIndex) bool {
		return containsFold(c.Key, needle) || containsCardText(c, ix, needle)
	}
}

// containsCardText 匹配标题、描述和标签，不包含任务编号。lowerNeedle 已经转为小写。
func containsCardText(c *Card, ix *boardIndex, lowerNeedle string) bool {
	return containsFold(c.Title, lowerNeedle) || containsFold(c.Description, lowerNeedle) ||
		slices.ContainsFunc(ix.tagNames(c), func(tag string) bool { return containsFold(tag, lowerNeedle) })
}

// buildTag 解析 tag:xxx，任务带有这个标签（不区分大小写）。
func buildTag(_, value string) (testFunc, error) {
	return func(c *Card, ix *boardIndex) bool {
		return slices.ContainsFunc(ix.tagNames(c), func(tag string) bool { return strings.EqualFold(tag, value) })
	}, nil
}

// buildColumn 解析 col:xxx，所在列的名称等于 xxx（不区分大小写），或者列的主键等于 xxx。
func buildColumn(_, value string) (testFunc, error) {
	id, _ := strconv.ParseInt(value, 10, 64)
	return func(c *Card, ix *boardIndex) bool {
		col, ok := ix.columns[c.ColumnID]
		return ok && (strings.EqualFold(col.Name, value) || (id > 0 && col.ID == id))
	}, nil
}

// buildKey 解析 key:xxx，任务编号等于 xxx（不区分大小写）。
func buildKey(_, value string) (testFunc, error) {
	return func(c *Card, _ *boardIndex) bool { return strings.EqualFold(c.Key, value) }, nil
}

// buildTitle 解析 title:xxx，标题里包含 xxx。
func buildTitle(_, value string) (testFunc, error) {
	needle := strings.ToLower(value)
	return func(c *Card, _ *boardIndex) bool { return containsFold(c.Title, needle) }, nil
}

// buildDesc 解析 desc:xxx，描述里包含 xxx。
func buildDesc(_, value string) (testFunc, error) {
	needle := strings.ToLower(value)
	return func(c *Card, _ *boardIndex) bool { return containsFold(c.Description, needle) }, nil
}

// buildClaimed 解析 claimed:xxx，任务正被名为 xxx 的 agent 领取并且租约有效。
func buildClaimed(_, value string) (testFunc, error) {
	return func(c *Card, ix *boardIndex) bool {
		return claimActive(c, ix.now) && strings.EqualFold(c.ClaimedBy, value)
	}, nil
}
