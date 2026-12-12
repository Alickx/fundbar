// Package source reads funds and stock prices from the public endpoints of
// 天天基金 and 腾讯财经.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"fundbar/internal/calendar"
	"fundbar/internal/model"
)

// Client asks the endpoints. It is safe for concurrent use.
type Client struct {
	HTTP *http.Client

	mu sync.Mutex
	// navLists is when the net worth list was last asked about each fund:
	// the list answers one fund at a time, and a fund needs it until its
	// data script catches up.
	navLists map[string]time.Time
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// cst is the funds' own time, which their publications follow.
var cst = calendar.CST

var errNotFound = errors.New("source: not found")

// Fund is what one request to the fund site tells about a fund.
type Fund struct {
	Code string
	Name string
	// Navs is the fund's net asset value each day, oldest first.
	Navs []model.Nav
	// StockPosition is the share of the fund's assets that stocks take, in
	// percent, as the latest report says.
	StockPosition float64
	// Symbols are the stocks in the fund's latest report, as "sh600519".
	Symbols []string
	// Industries is the fund's allocation by industry in its latest report,
	// heaviest first.
	Industries []model.Industry
	// IndustryReport is the date of that report.
	IndustryReport string
	// IndustriesLoaded tells a cache without industries from one whose
	// report simply holds none.
	IndustriesLoaded bool
	// ManagerTerms is the fund's management in turn, newest first, as its
	// manager page lists it. An empty list means the page had none to read.
	ManagerTerms []ManagerTerm
}

// ManagerTerm is one management team's term: its first and last day, and its
// members. A term that has not ended has "至今" for its last day.
type ManagerTerm struct {
	Start string
	End   string
	Names []string
}

func (c *Client) get(ctx context.Context, url, referer string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", referer)
	req.Header.Set("Accept", "*/*")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 32<<20))
}

const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"

// Fund reads a fund's name, net asset value history and holdings from its
// page's data script, and any value the script has yet to catch up with from
// the list of the fund's net worth.
func (c *Client) Fund(ctx context.Context, code string) (*Fund, error) {
	url := "https://fund.eastmoney.com/pingzhongdata/" + code + ".js"
	body, err := c.get(ctx, url, "https://fund.eastmoney.com/"+code+".html")
	if err != nil {
		return nil, err
	}
	src := string(body)
	if !strings.Contains(src, "Data_netWorthTrend") {
		return nil, errNotFound
	}
	f := &Fund{Code: code, Name: strings.Clone(jsString(src, "fS_name"))}
	if f.Name == "" {
		return nil, errNotFound
	}

	if raw := jsArray(src, "Data_netWorthTrend"); raw != "" {
		var rows []struct {
			X            int64   `json:"x"`
			Y            float64 `json:"y"`
			EquityReturn float64 `json:"equityReturn"`
		}
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			return nil, fmt.Errorf("net worth: %w", err)
		}
		f.Navs = make([]model.Nav, 0, len(rows)+1)
		for _, r := range rows {
			if r.Y <= 0 || r.X <= 0 {
				continue
			}
			f.Navs = append(f.Navs, model.Nav{
				Date: time.UnixMilli(r.X).Format("2006-01-02"),
				Unit: r.Y,
				Pct:  r.EquityReturn,
			})
		}
		// 累计净值, which the same script holds as [[ms, value], …].
		if raw := jsArray(src, "Data_ACWorthTrend"); raw != "" {
			var rows [][]float64
			if json.Unmarshal([]byte(raw), &rows) == nil {
				acc := make(map[string]float64, len(rows))
				for _, r := range rows {
					if len(r) >= 2 && r[0] > 0 {
						acc[time.UnixMilli(int64(r[0])).Format("2006-01-02")] = r[1]
					}
				}
				for i := range f.Navs {
					f.Navs[i].Acc = acc[f.Navs[i].Date]
				}
			}
		}
	}
	if len(f.Navs) == 0 {
		return nil, errNotFound
	}

	// The data script is written once an evening and can lag behind the
	// day's publication: the net worth list holds the value first.
	if last, at := f.Navs[len(f.Navs)-1].Date, time.Now(); last < navDue(at) && c.navListDue(code, at) {
		f.Navs = append(f.Navs, c.latestNavs(ctx, code, last)...)
	}

	if raw := jsArray(src, "Data_fundSharesPositions"); raw != "" {
		var rows [][]float64
		if json.Unmarshal([]byte(raw), &rows) == nil && len(rows) > 0 {
			f.StockPosition = rows[len(rows)-1][1]
		}
	}
	if raw := jsArray(src, "stockCodesNew"); raw != "" {
		var codes []string
		if json.Unmarshal([]byte(raw), &codes) == nil {
			for _, c := range codes {
				if s := Symbol(c); s != "" {
					f.Symbols = append(f.Symbols, s)
				}
			}
		}
	}
	return f, nil
}

// navHour is the evening hour from which a fund's day's value is
// published.
const navHour = 19

// navDue is the newest date whose net asset value should be published by
// at: today from the evening on, and the previous trading day before that. A
// fund publishes nothing on a weekend or a holiday, and the list then simply
// holds no newer value.
func navDue(at time.Time) string {
	t := at.In(cst)
	// A day the market does not trade publishes nothing, whatever the hour.
	if !calendar.IsTradingDay(t) {
		return calendar.PrevTradingDay(t).Format("2006-01-02")
	}
	// Before the evening's publication, the previous trading day's value is
	// the newest.
	if t.Hour() < navHour {
		return calendar.PrevTradingDay(t).Format("2006-01-02")
	}
	return t.Format("2006-01-02")
}

// navListEvery is how long to wait before asking the net worth list again
// about a fund whose data script still lacks the day's value.
const navListEvery = 30 * time.Minute

// navListDue reports that the net worth list should be asked about a fund,
// and records the asking.
func (c *Client) navListDue(code string, at time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.navLists[code]; ok && at.Before(last.Add(navListEvery)) {
		return false
	}
	if c.navLists == nil {
		c.navLists = make(map[string]time.Time)
	}
	c.navLists[code] = at
	return true
}

// latestNavs reads a fund's net asset values newer than since from the list
// of its net worth.
func (c *Client) latestNavs(ctx context.Context, code, since string) []model.Nav {
	url := "https://api.fund.eastmoney.com/f10/lsjz?fundCode=" + code +
		"&pageIndex=1&pageSize=10"
	body, err := c.get(ctx, url, "https://fundf10.eastmoney.com/jjjz_"+code+".html")
	if err != nil {
		return nil
	}
	return parseNavList(body, since)
}

// parseNavList reads the values of the net worth list newer than since,
// oldest first. The numbers come as text, and a day without a change, as a
// fund's first day, carries none.
func parseNavList(body []byte, since string) []model.Nav {
	var res struct {
		Data struct {
			Rows []struct {
				Date string `json:"FSRQ"`
				Unit string `json:"DWJZ"`
				Acc  string `json:"LJJZ"`
				Pct  string `json:"JZZZL"`
			} `json:"LSJZList"`
		} `json:"Data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil
	}
	var out []model.Nav
	for _, row := range res.Data.Rows {
		date := strings.TrimSpace(row.Date)
		if date <= since {
			continue
		}
		unit, err := strconv.ParseFloat(strings.TrimSpace(row.Unit), 64)
		if err != nil || unit <= 0 {
			continue
		}
		acc, _ := strconv.ParseFloat(strings.TrimSpace(row.Acc), 64)
		pct, _ := strconv.ParseFloat(strings.TrimSpace(row.Pct), 64)
		out = append(out, model.Nav{Date: date, Unit: unit, Acc: acc, Pct: pct})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// Managers reads the fund's management in turn, newest first, from the page
// of its 基金经理变动一览.
func (c *Client) Managers(ctx context.Context, code string) ([]ManagerTerm, error) {
	url := "https://fundf10.eastmoney.com/jjjl_" + code + ".html"
	body, err := c.get(ctx, url, url)
	if err != nil {
		return nil, err
	}
	return parseManagers(string(body)), nil
}

// maxReports is how many quarterly reports a fund's holdings history keeps:
// the quarters of the newest report's year, and the newest of the year before
// when that year holds fewer than maxReports of them.
const maxReports = 4

// Report is the holdings of one quarterly report.
type Report struct {
	// Label is the quarter the report covers, as the site names it:
	// "2026年3季度".
	Label string
	// Date is the day the report closes on: "2026-09-30".
	Date string
	// Holdings are the stocks the report discloses, heaviest first.
	Holdings []model.Holding
}

// Holdings reads the stocks of a fund's recent quarterly reports, newest
// first, at most maxReports of them, from the page of its 持仓.
func (c *Client) Holdings(ctx context.Context, code string) ([]Report, error) {
	src, err := c.holdings(ctx, code, "")
	if err != nil {
		return nil, err
	}
	reports := parseReports(src)
	// A page holds one year's tables: the newest report's year, or nothing
	// at all early in a year that has published no report yet. The history
	// asks the years before it for what is missing.
	oldest := 0
	if len(reports) > 0 {
		oldest = yearOf(reports[len(reports)-1].Date)
	}
	cur := curYearOf(src)
	for _, year := range yearsOf(src) {
		if len(reports) >= maxReports {
			break
		}
		if year == cur || (oldest > 0 && year >= oldest) {
			continue
		}
		page, err := c.holdings(ctx, code, strconv.Itoa(year))
		if err != nil {
			// The reports read so far are still worth showing.
			break
		}
		older := parseReports(page)
		if len(older) == 0 {
			// No table of a year means none of the years before it either.
			break
		}
		if oldest == 0 {
			oldest = yearOf(older[len(older)-1].Date)
		}
		reports = append(reports, older...)
	}
	if len(reports) > maxReports {
		reports = reports[:maxReports]
	}
	if len(reports) == 0 {
		return nil, errNotFound
	}
	return reports, nil
}

// holdings reads the holdings tables of one year, the newest year when year
// is "".
func (c *Client) holdings(ctx context.Context, code, year string) (string, error) {
	url := "https://fundf10.eastmoney.com/FundArchivesDatas.aspx?type=jjcc&code=" + code + "&topline=10"
	if year != "" {
		url += "&year=" + year
	}
	body, err := c.get(ctx, url, "https://fundf10.eastmoney.com/ccmx_"+code+".html")
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// Industries reads the fund's allocation by industry in its latest report,
// heaviest first.
func (c *Client) Industries(ctx context.Context, code string) ([]model.Industry, string, error) {
	url := "https://api.fund.eastmoney.com/f10/HYPZ/?fundCode=" + code + "&year="
	body, err := c.get(ctx, url, "https://fundf10.eastmoney.com/hytz_"+code+".html")
	if err != nil {
		return nil, "", err
	}
	var res struct {
		Data struct {
			QuarterInfos []struct {
				Report string `json:"JZRQ"`
				Rows   []struct {
					Name   string `json:"HYMC"`
					Weight string `json:"ZJZBL"`
				} `json:"HYPZInfo"`
			} `json:"QuarterInfos"`
		} `json:"Data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, "", fmt.Errorf("industries: %w", err)
	}
	if len(res.Data.QuarterInfos) == 0 {
		return nil, "", nil
	}
	latest := res.Data.QuarterInfos[0]
	industries := make([]model.Industry, 0, len(latest.Rows))
	for _, row := range latest.Rows {
		name := strings.TrimSpace(row.Name)
		weight, err := strconv.ParseFloat(strings.TrimSpace(row.Weight), 64)
		if name == "" || err != nil || weight <= 0 {
			continue
		}
		industries = append(industries, model.Industry{Name: name, Weight: weight})
	}
	if len(industries) == 0 {
		return nil, latest.Report, nil
	}
	sort.SliceStable(industries, func(i, j int) bool {
		return industries[i].Weight > industries[j].Weight
	})
	return industries, latest.Report, nil
}

// Profiles reads the industry and themes of stocks, in one request per
// batch. Eastmoney also returns each stock's regional board (f102), which
// names a province rather than a business and so is not read.
func (c *Client) Profiles(ctx context.Context, symbols []string) (map[string]model.StockProfile, error) {
	out := make(map[string]model.StockProfile, len(symbols))
	const chunk = 60
	for start := 0; start < len(symbols); start += chunk {
		end := min(start+chunk, len(symbols))
		if err := c.profilesChunk(ctx, symbols[start:end], out); err != nil {
			return out, err
		}
	}
	// A stock the endpoint knows nothing about still has a place, so that
	// it is not asked for again every refresh.
	for _, symbol := range symbols {
		if _, ok := out[symbol]; !ok {
			out[symbol] = model.StockProfile{}
		}
	}
	return out, nil
}

func (c *Client) profilesChunk(ctx context.Context, symbols []string, out map[string]model.StockProfile) error {
	var secids []string
	byCode := make(map[string]string, len(symbols))
	for _, symbol := range symbols {
		sid, ok := secID(symbol)
		if !ok {
			continue
		}
		secids = append(secids, sid)
		byCode[symbol[2:]] = symbol
	}
	if len(secids) == 0 {
		return nil
	}
	url := "https://push2.eastmoney.com/api/qt/ulist.np/get?secids=" +
		strings.Join(secids, ",") + "&fields=f12,f100,f103"
	body, err := c.get(ctx, url, "https://quote.eastmoney.com/")
	if err != nil {
		return err
	}
	var res struct {
		Data struct {
			Rows []struct {
				Code     string `json:"f12"`
				Industry string `json:"f100"`
				Concepts string `json:"f103"`
			} `json:"diff"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("profiles: %w", err)
	}
	for _, row := range res.Data.Rows {
		symbol := byCode[row.Code]
		if symbol == "" {
			continue
		}
		out[symbol] = model.StockProfile{
			Industry: strings.TrimSpace(row.Industry),
			Concepts: splitConcepts(row.Concepts),
		}
	}
	return nil
}

// secID turns "sh600519" into Eastmoney's "1.600519".
func secID(symbol string) (string, bool) {
	if len(symbol) < 3 {
		return "", false
	}
	switch symbol[:2] {
	case "sh":
		return "1." + symbol[2:], true
	case "sz":
		return "0." + symbol[2:], true
	case "hk":
		return "116." + symbol[2:], true
	case "us":
		return "105." + symbol[2:], true
	}
	return "", false
}

func splitConcepts(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// parseManagers reads the rows of the 基金经理变动一览 table. Only the table
// itself is read: the page holds other tables below it.
func parseManagers(src string) []ManagerTerm {
	i := strings.Index(src, "基金经理变动一览")
	if i < 0 {
		return nil
	}
	src = src[i:]
	i = strings.Index(src, "<table")
	if i < 0 {
		return nil
	}
	src = src[i:]
	if j := strings.Index(src, "</table>"); j >= 0 {
		src = src[:j]
	}
	var out []ManagerTerm
	for _, row := range strings.Split(src, "<tr")[1:] {
		cells := tableCells(row)
		if len(cells) < 3 {
			continue
		}
		start := cleanDate(cells[0])
		if start == "" {
			continue
		}
		end := cleanTag(cells[1])
		if end != "至今" {
			if end = cleanDate(end); end == "" {
				continue
			}
		}
		names := cellNames(cells[2])
		if len(names) == 0 {
			continue
		}
		out = append(out, ManagerTerm{Start: start, End: end, Names: names})
	}
	return out
}

// tableCells returns the bodies of a row's cells, in order.
func tableCells(row string) []string {
	var cells []string
	for _, part := range strings.Split(row, "<td")[1:] {
		if i := strings.IndexByte(part, '>'); i >= 0 {
			cells = append(cells, part[i+1:])
		}
	}
	return cells
}

// cleanDate reads a day from a cell, and reports none when the cell does not
// hold one.
func cleanDate(cell string) string {
	date := cleanTag(cell)
	if len(date) != 10 {
		return ""
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return ""
	}
	return date
}

// cellNames reads the names in a cell: one per link, or the cell's own text
// when it has no links.
func cellNames(cell string) []string {
	var names []string
	seen := map[string]bool{}
	for _, part := range strings.Split(cell, "<a")[1:] {
		if i := strings.IndexByte(part, '>'); i >= 0 {
			text := part[i+1:]
			if j := strings.Index(text, "</a>"); j >= 0 {
				text = text[:j]
			}
			name := cleanTag(text)
			if name != "" && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		if name := cleanTag(cell); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// quarterRE finds the quarter a report's heading names.
var quarterRE = regexp.MustCompile(`\d{4}年[1-4]季度`)

// parseReports reads the quarterly tables of a holdings page: each one's
// quarter, the day it closes on, and the stocks it discloses.
func parseReports(src string) []Report {
	var out []Report
	parts := strings.Split(src, "<h4 class='t'>")
	for _, part := range parts[1:] {
		holdings := parseHoldings(part)
		if len(holdings) == 0 {
			continue
		}
		out = append(out, Report{
			Label:    strings.Clone(quarterRE.FindString(part)),
			Date:     reportDate(part),
			Holdings: holdings,
		})
	}
	return out
}

// reportDate takes the closing day out of a report's heading.
func reportDate(s string) string {
	i := strings.Index(s, "截止至：")
	if i < 0 {
		return ""
	}
	rest := s[i+len("截止至："):]
	if j := strings.Index(rest, "</font>"); j >= 0 {
		rest = rest[:j]
	}
	return cleanTag(rest)
}

// yearsOf lists the years the page has reports for, newest first.
func yearsOf(src string) []int {
	i := strings.Index(src, "arryear:[")
	if i < 0 {
		return nil
	}
	rest := src[i+len("arryear:["):]
	if j := strings.IndexByte(rest, ']'); j >= 0 {
		rest = rest[:j]
	}
	var years []int
	for _, field := range strings.Split(rest, ",") {
		if year, err := strconv.Atoi(strings.TrimSpace(field)); err == nil {
			years = append(years, year)
		}
	}
	return years
}

// curYearOf is the year the page takes as the current one.
func curYearOf(src string) int {
	i := strings.Index(src, "curyear:")
	if i < 0 {
		return 0
	}
	return numberAt(src[i+len("curyear:"):])
}

// yearOf takes the year out of a date, "2026" out of "2026-09-30".
func yearOf(date string) int { return numberAt(date) }

// numberAt reads the number the text starts with, 0 when it starts with
// something else.
func numberAt(s string) int {
	n := 0
	for i := 0; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		n = n*10 + int(s[i]-'0')
	}
	return n
}

// parseHoldings reads the stocks of the holdings tables in a fragment: a
// whole page of them, or the one report parseReports cut out of it.
func parseHoldings(src string) []model.Holding {
	var out []model.Holding
	for _, row := range strings.Split(src, "<tr") {
		link := ""
		if i := strings.Index(row, "unify/r/"); i >= 0 {
			link = row[i+len("unify/r/"):]
			if j := strings.IndexAny(link, "'\""); j >= 0 {
				link = link[:j]
			}
		}
		// A stock whose exchange has no price here still shows, without a
		// symbol, as the holdings of a fund that buys abroad do.
		symbol := Symbol(link)
		_, code, _ := strings.Cut(link, ".")
		name := stockName(row, code)
		// The weight is the row's only percent cell. Which cells are
		// right-aligned and which left depends on the fund's page, so both
		// are read; the day's change beside them is filled in by script.
		var weight float64
		for _, cell := range strings.Split(row, "<td")[1:] {
			// The split left the cell's own tag on its text.
			rest := cell[strings.IndexByte(cell, '>')+1:]
			text := strings.TrimSpace(cleanTag(rest))
			if strings.HasSuffix(text, "%") {
				weight, _ = strconv.ParseFloat(strings.TrimSuffix(text, "%"), 64)
				break
			}
		}
		if weight <= 0 {
			continue
		}
		out = append(out, model.Holding{
			Symbol: symbol,
			Code:   strings.Clone(code),
			Name:   name,
			Weight: weight,
		})
	}
	return out
}

// stockName takes the stock's name out of its row: the text of the first
// link that is not the code itself. Which cell holds the name, and how it is
// aligned, differs between a fund's page and a fund buying abroad.
func stockName(row, code string) string {
	for _, link := range strings.Split(row, "<a")[1:] {
		i := strings.IndexByte(link, '>')
		j := strings.Index(link, "</a>")
		if i < 0 || j < i {
			continue
		}
		if name := strings.TrimSpace(cleanTag(link[i+1 : j])); name != "" && name != code {
			return name
		}
	}
	return ""
}

// cleanTag takes the text out of the first cell or link of a fragment.
func cleanTag(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	out := strings.TrimSpace(b.String())
	if i := strings.IndexAny(out, "&"); i >= 0 {
		out = out[:i]
	}
	return strings.TrimSpace(out)
}

// Symbol turns "1.600519" into "sh600519", and "116.00700" into "hk00700".
func Symbol(dotted string) string {
	market, code, ok := strings.Cut(strings.TrimSpace(dotted), ".")
	if !ok {
		return ""
	}
	if code == "" {
		return ""
	}
	switch market {
	case "1":
		return "sh" + code
	case "0":
		return "sz" + code
	case "116", "128", "113", "124":
		return "hk" + code
	case "105", "106", "107":
		return "us" + code
	}
	return ""
}

// Search asks the fund site for funds matching a word or a code.
func (c *Client) Search(ctx context.Context, key string) ([]Hit, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, nil
	}
	url := "https://fundsuggest.eastmoney.com/FundSearch/api/FundSearchAPI.ashx?m=1&key=" +
		strings.NewReplacer(" ", "%20").Replace(key)
	body, err := c.get(ctx, url, "https://fund.eastmoney.com/")
	if err != nil {
		return nil, err
	}
	hits, err := parseSearch(body)
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// parseSearch reads the answer of the search, which holds funds, indices and
// stocks alike.
func parseSearch(body []byte) ([]Hit, error) {
	var res struct {
		Datas []struct {
			Code         string `json:"CODE"`
			Name         string `json:"NAME"`
			CategoryDesc string `json:"CATEGORYDESC"`
			// The rest of a fund's entry holds numbers of more than one
			// type, which a search does not need.
			FundBaseInfo struct {
				Type string `json:"FTYPE"`
			} `json:"FundBaseInfo"`
		} `json:"Datas"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	hits := make([]Hit, 0, len(res.Datas))
	for _, d := range res.Datas {
		// Indices and stocks answer too: only funds have a value to show.
		if d.Code == "" || d.Name == "" || d.CategoryDesc != "基金" {
			continue
		}
		hits = append(hits, Hit{Code: d.Code, Name: d.Name, Type: d.FundBaseInfo.Type})
	}
	return hits, nil
}

// Hit is a fund a search found.
type Hit struct {
	Code string
	Name string
	Type string
}

// Quotes reads the prices of stocks now, in one request.
func (c *Client) Quotes(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote, len(symbols))
	const chunk = 60
	for start := 0; start < len(symbols); start += chunk {
		end := min(start+chunk, len(symbols))
		if err := c.quotesChunk(ctx, symbols[start:end], out); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (c *Client) quotesChunk(ctx context.Context, symbols []string, out map[string]model.Quote) error {
	if len(symbols) == 0 {
		return nil
	}
	url := "https://qt.gtimg.cn/q=" + strings.Join(symbols, ",")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", "https://gu.qq.com/")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("quotes: %s", res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	text, err := simplifiedchinese.GBK.NewDecoder().Bytes(raw)
	if err != nil {
		text = raw
	}
	parseQuotes(string(text), out)
	return nil
}

// parseQuotes reads a GBK-decoded answer of the quote endpoint into out. A
// stock and an index share the layout: price, the time, and the day's change
// by the same fields.
func parseQuotes(text string, out map[string]model.Quote) {
	for _, part := range strings.Split(text, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		symbol := strings.TrimPrefix(strings.TrimSpace(name), "v_")
		fields := strings.Split(strings.Trim(strings.TrimSpace(value), `"`), "~")
		if len(fields) < 33 {
			continue
		}
		price, err1 := strconv.ParseFloat(fields[3], 64)
		pct, err2 := strconv.ParseFloat(fields[32], 64)
		if err1 != nil || err2 != nil || price <= 0 {
			continue
		}
		symbol = strings.Clone(symbol)
		q := model.Quote{Symbol: symbol, Price: price, Pct: pct}
		if at := parseQuoteTime(fields[30]); !at.IsZero() {
			q.At = at
		}
		out[symbol] = q
	}
}

func parseQuoteTime(s string) time.Time {
	for _, layout := range []string{"20060102150405", "2006/01/02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, strings.TrimSpace(s), time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// jsString reads a string a script sets, as fS_name = "…".
func jsString(src, name string) string {
	i := strings.Index(src, name+" = \"")
	if i < 0 {
		return ""
	}
	rest := src[i+len(name)+4:]
	if j := strings.IndexByte(rest, '"'); j >= 0 {
		return rest[:j]
	}
	return ""
}

// jsArray reads an array a script sets, as Data_netWorthTrend = […]; it
// returns the array's JSON.
func jsArray(src, name string) string {
	i := strings.Index(src, name+" =")
	if i < 0 {
		return ""
	}
	rest := src[i+len(name)+2:]
	j := strings.IndexByte(rest, '[')
	if j < 0 {
		return ""
	}
	start := j
	depth := 0
	inString := false
	for k := j; k < len(rest); k++ {
		c := rest[k]
		switch {
		case inString:
			if c == '\\' {
				k++
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return rest[start : k+1]
			}
		}
	}
	return ""
}
