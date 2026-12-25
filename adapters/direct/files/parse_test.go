package files_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/files"
)

// shown writes a reading for comparison: the columns with their types, then the rows, ∅ for no value.
func shown(v files.Reading) string {
	var b strings.Builder
	for i, c := range v.Content.Columns {
		if i > 0 {
			b.WriteString(" | ")
		}
		b.WriteString(c.Name + ":" + c.Type)
		if c.Nullable {
			b.WriteString("?")
		}
	}
	for _, row := range v.Content.Rows {
		cells := []string{}
		for _, c := range row {
			if c == nil {
				cells = append(cells, "∅")
			} else {
				cells = append(cells, strings.ReplaceAll(*c, "\n", "⏎"))
			}
		}
		b.WriteString("\n" + strings.Join(cells, " | "))
	}
	return b.String()
}

func said(v files.Reading) []string {
	out := []string{}
	for _, p := range v.Problems {
		out = append(out, fmt.Sprintf("%d,%d %s", p.Row, p.Column, p.Code))
	}
	return out
}

func noted(v files.Reading) []string {
	out := []string{}
	for _, n := range v.Notes {
		out = append(out, fmt.Sprintf("%d %s %v of %d", n.Column, n.Code, n.Rows, n.Count))
	}
	return out
}

func family(pairs ...string) map[string]direct.Family {
	out := map[string]direct.Family{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i]] = direct.Family(pairs[i+1])
	}
	return out
}

// What a person copies out of a spreadsheet, or saves of one, is the table they saw.
func TestATextIsTheTableItWritesOut(t *testing.T) {
	for name, c := range map[string]struct {
		text   string
		choice files.Choice
		want   string
		notes  []string
	}{
		"copied out of a spreadsheet": {text: "仓库\t月份\t预算\t达成\r\nSH01\t2026/1/31\t1,200\t0.95\r\nCD01\t2026/2/28\t-80\t1\r\n",
			want: "仓库:string | 月份:date | 预算:integer | 达成:decimal(3,2)\nSH01 | 2026-01-31 | 1200 | 0.95\nCD01 | 2026-02-28 | -80 | 1", notes: []string{"3 GROUPED_NUMBERS [2] of 1"}},
		"a CSV file": {text: "\ufeffcode,name,amount\n0012,\"Smith, \"\"J\"\"\",\"1,234,567.80\"\n0013,\"two\nlines\",0\n",
			want: "code:string | name:string | amount:decimal(9,2)\n0012 | Smith, \"J\" | 1234567.80\n0013 | two⏎lines | 0", notes: []string{"3 GROUPED_NUMBERS [2] of 1"}},
		"no line end at the end":                     {text: "a,b\n1,x", want: "a:integer | b:string\n1 | x"},
		"old line ends":                              {text: "a,b\r1,x\r2,y\r", want: "a:integer | b:string\n1 | x\n2 | y"},
		"cells without a value, and with only space": {text: "a\tb\n1\t \n\u3000\ty\n", want: "a:integer? | b:string?\n1 | ∅\n∅ | y"},
		"space around a cell":                        {text: "a \t b\n 1\u00a0\t\u200bx y \n", want: "a:integer | b:string\n1 | x y"},
		"a name in two lines":                        {text: "\"amount\n(CNY)\"\tb\n1\t2\n", want: "amount (CNY):integer | b:integer\n1 | 2"},
		"the empty part of the sheet":                {text: "\n\t\t\na\tb\t\t\n1\t2\t\t\n\t\t\t\n3\t4\t\t\n\t\t\t\n\t\t\t\n", want: "a:integer | b:integer\n1 | 2\n3 | 4", notes: []string{"0 BLANK_ROWS_LEFT_OUT [5] of 1"}},
		"a quote that is a character of a cell":      {text: "size\tname\n5\" pipe\t\"big\" one\n\"6\"\" pipe\"\t\"\"\n", want: "size:string | name:string?\n5\" pipe | \"big\" one\n6\" pipe | ∅"},
		"a comma in a cell that is apart by tabs":    {text: "a\tb\n1,5\tx, y\n", want: "a:string | b:string\n1,5 | x, y"},
		"dates with the year first": {text: "a\tb\tc\td\n2026-12-24\t2026.1.2\t2026年3月4日\t2026/12/4\n",
			want: "a:date | b:date | c:date | d:date\n2026-12-24 | 2026-01-02 | 2026-03-04 | 2026-12-04"},
		"times": {text: "a\tb\tc\n2026/12/24 8:05\t2026-12-24T08:05:09.5\t2026-12-24T08:05:09+08:00\n",
			want: "a:time | b:time | c:instant\n2026-12-24T08:05:00 | 2026-12-24T08:05:09.5 | 2026-12-24T00:05:09Z"},
		"true and false":                              {text: "a\tb\nTRUE\t是\nFALSE\t否\n", want: "a:boolean | b:string\ntrue | 是\nfalse | 否"},
		"yes and no, when somebody says so":           {text: "b\n是\n否\n", choice: files.Choice{Types: family("b", "boolean")}, want: "b:boolean\ntrue\nfalse"},
		"digits that name something":                  {text: "a\tb\tc\n007\t110101199001011234\t12\n10\t2\t3\n", want: "a:string | b:string | c:integer\n007 | 110101199001011234 | 12\n10 | 2 | 3", notes: nil},
		"digits, when somebody says they are numbers": {text: "a\n007\n10\n", choice: files.Choice{Types: family("a", "integer")}, want: "a:integer\n7\n10"},
		"numbers, when somebody says they are names":  {text: "a\n1,000\n10\n", choice: files.Choice{Types: family("a", "string")}, want: "a:string\n1,000\n10"},
		"a day written as a number":                   {text: "a\tb\n20261224\t20261224\n", choice: files.Choice{Types: family("b", "date")}, want: "a:integer | b:date\n20261224 | 2026-12-24"},
		"a period is no day":                          {text: "a\tb\n2026年12月\t2026-12\n", want: "a:string | b:string\n2026年12月 | 2026-12"},
		"what a spreadsheet rounded": {text: "a\n123456789012345000\n1\n", want: "a:string\n123456789012345000\n1",
			notes: []string{"1 DIGITS_MAY_BE_LOST [2] of 1"}},
		"one column, with commas":            {text: "a\n1,000\n\"x, y\"\n", want: "a:string\n1,000\nx, y"},
		"a name with a comma and a line end": {text: "\"a, b\nc\",d\n1,2\n", want: "a, b c:integer | d:integer\n1 | 2"},
		"a name with a quote":                {text: "5\" a\tb\n1\t2\n", want: "5\" a:integer | b:integer\n1 | 2"},
		"mostly numbers":                     {text: "a\n1\n2.5\n待定\n3\n", want: "a:string\n1\n2.5\n待定\n3", notes: []string{"1 MOSTLY_ANOTHER_TYPE [4] of 1"}},
		"percentages":                        {text: "a\n12.5%\n3%\n", want: "a:string\n12.5%\n3%", notes: []string{"1 PERCENT [2 3] of 2"}},
		"sums of money":                      {text: "a\n¥1,200.00\n￥3\n8 元\n", want: "a:string\n¥1,200.00\n￥3\n8 元", notes: []string{"1 CURRENCY_SIGN [2 3 4] of 3"}},
		"an accountant's":                    {text: "a\n(1,200.00)\n(3)\n7\n", want: "a:string\n(1,200.00)\n(3)\n7", notes: []string{"1 NEGATIVE_IN_PARENTHESES [2 3] of 2"}},
		"days without a year":                {text: "a\n24/12/2026\n1/2/26\n", want: "a:string\n24/12/2026\n1/2/26", notes: []string{"1 DATE_WITHOUT_THE_YEAR_FIRST [2 3] of 2"}},
		"a row of totals":                    {text: "a\tb\nx\t1\ny\t2\n合 计：\t3\n", want: "a:string | b:integer\nx | 1\ny | 2\n合 计： | 3", notes: []string{"0 ROW_LOOKS_LIKE_A_TOTAL [4] of 1"}},
		"the type of before":                 {text: "a\tb\tc\n1\t2\t\n", choice: files.Choice{Like: []direct.SourceColumn{{Name: "a", Family: "string"}, {Name: "b", Family: "decimal"}, {Name: "c", Family: "date"}}}, want: "a:string | b:decimal(1,0) | c:date?\n1 | 2 | ∅"},
		"a type that no longer":              {text: "a\tb\n1.5\tx\n", choice: files.Choice{Like: []direct.SourceColumn{{Name: "a", Family: "integer"}, {Name: "b", Family: "decimal"}}}, want: "a:decimal(2,1) | b:string\n1.5 | x"},
		"a word before the type":             {text: "a\n1\n", choice: files.Choice{Types: family("a", "decimal"), Like: []direct.SourceColumn{{Name: "a", Family: "string"}}}, want: "a:decimal(1,0)\n1"},
	} {
		t.Run(name, func(t *testing.T) {
			got := files.Read(c.text, c.choice)
			if len(got.Problems) > 0 || got.Count > 0 {
				t.Fatal(said(got))
			}
			if s := shown(got); s != c.want {
				t.Errorf("got\n%s\nwant\n%s", s, c.want)
			}
			if n := noted(got); !slices.Equal(n, c.notes) && len(n)+len(c.notes) > 0 {
				t.Errorf("notes %q, want %q", n, c.notes)
			}
			if !got.Content.Valid() {
				t.Error("a store does not take it")
			}
		})
	}
}

// What cannot be taken exactly is not taken, and every place of it is said at once.
func TestWhatIsNotExactIsRefused(t *testing.T) {
	wide := strings.Repeat("x\t", direct.MaxFileColumns) + "x"
	names := []string{}
	for i := range direct.MaxFileColumns + 1 {
		names = append(names, fmt.Sprint("c", i))
	}
	for name, c := range map[string]struct {
		text  string
		types map[string]direct.Family
		want  []string
	}{
		"nothing":                         {text: " \n\t\n", want: []string{"0,0 NO_ROWS"}},
		"names and no rows":               {text: "a,b\n\n", want: []string{"0,0 NO_ROWS"}},
		"a column without a name":         {text: "a\t\tc\n1\t2\t3\n", want: []string{"1,2 COLUMN_WITHOUT_A_NAME"}},
		"a last column without a name":    {text: "a\tb\t\n1\t2\t3\n", want: []string{"1,3 COLUMN_WITHOUT_A_NAME"}},
		"a title over the names":          {text: "2027 年预算\t\t\n仓库\t月份\t预算\n", want: []string{"1,2 COLUMN_WITHOUT_A_NAME", "1,3 COLUMN_WITHOUT_A_NAME"}},
		"two columns of one name":         {text: "a, a ,b\n1,2,3\n", want: []string{"1,2 COLUMN_NAMED_TWICE"}},
		"a name too long":                 {text: strings.Repeat("长", 43) + ",b\n1,2\n", want: []string{"1,1 COLUMN_NAME_TOO_LONG"}},
		"a row too short":                 {text: "a,b\n1,2\n3\n", want: []string{"3,0 ROW_OF_ANOTHER_WIDTH"}},
		"a row too long":                  {text: "a,b\n1,2,3\n1,2,\n", want: []string{"2,0 ROW_OF_ANOTHER_WIDTH"}},
		"a quote that does not close":     {text: "a,b\n1,\"x\n2,y\n", want: []string{"2,0 QUOTES_DO_NOT_CLOSE"}},
		"a quote inside":                  {text: "a,b\n1,\"x\"y\n", want: []string{"2,0 QUOTES_DO_NOT_CLOSE"}},
		"errors of the spreadsheet":       {text: "a\tb\n#N/A\t1\n######\t#REF!\n", want: []string{"2,1 SPREADSHEET_ERROR", "3,1 SPREADSHEET_ERROR", "3,2 SPREADSHEET_ERROR"}},
		"a number the spreadsheet cut":    {text: "a\n1.23457E+14\n", want: []string{"2,1 DIGITS_LOST"}},
		"the same, said to be a text":     {text: "a\n1.23457E+14\n", types: family("a", "string"), want: []string{"2,1 DIGITS_LOST"}},
		"a file read as something else":   {text: "a\n\ufffd\ufffd\n", want: []string{"2,1 UNREADABLE_CHARACTER"}},
		"a control character":             {text: "a\nx\x01\n", want: []string{"2,1 UNREADABLE_CHARACTER"}},
		"a text too long":                 {text: "a\n" + strings.Repeat("x", 4097) + "\n", want: []string{"2,1 TEXT_TOO_LONG"}},
		"no number":                       {text: "a\n1\nx\n1,23\n12%\n¥3\n(4)\n1.\n.5\n+1\n1 000\n", types: family("a", "decimal"), want: []string{"3,1 NOT_A_NUMBER", "4,1 NOT_A_NUMBER", "5,1 PERCENT", "6,1 CURRENCY_SIGN", "7,1 NEGATIVE_IN_PARENTHESES", "8,1 NOT_A_NUMBER", "9,1 NOT_A_NUMBER", "10,1 NOT_A_NUMBER", "11,1 NOT_A_NUMBER"}},
		"no whole number":                 {text: "a\n1.0\n1.5\n", types: family("a", "integer"), want: []string{"3,1 NOT_A_WHOLE_NUMBER"}},
		"a number too long":               {text: "a\n" + strings.Repeat("9", 101) + "\n", types: family("a", "integer"), want: []string{"2,1 NUMBER_TOO_LONG"}},
		"no day":                          {text: "a\n2026-02-30\n2026-1\n24/12/2026\n2026/1-2\n20261301\n", types: family("a", "date"), want: []string{"2,1 NOT_A_DATE", "3,1 NOT_A_DATE", "4,1 DATE_WITHOUT_THE_YEAR_FIRST", "5,1 NOT_A_DATE", "6,1 NOT_A_DATE"}},
		"no time":                         {text: "a\n2026-12-24\n2026-12-24 25:00\n2026-12-24 8:00Z\n2026-12-24 8:00 AM\n", types: family("a", "time"), want: []string{"2,1 NOT_A_TIME", "3,1 NOT_A_TIME", "4,1 NOT_A_TIME", "5,1 NOT_A_TIME"}},
		"neither true nor false":          {text: "a\n1\nyes\n", types: family("a", "boolean"), want: []string{"2,1 NOT_TRUE_OR_FALSE", "3,1 NOT_TRUE_OR_FALSE"}},
		"a type of a column not there":    {text: "a\n1\n", types: family("b", "date"), want: []string{"0,0 TYPE_OF_NO_COLUMN"}},
		"too many columns":                {text: strings.Join(names, "\t") + "\n" + wide + "\n", want: []string{"1,0 TOO_MANY_COLUMNS"}},
		"too many rows":                   {text: "a\n" + strings.Repeat("1\n", direct.MaxFileRows+1), want: []string{"0,0 TOO_MANY_ROWS"}},
		"problems of two columns, by row": {text: "a,b\n#N/A,1\n2,#N/A\n", want: []string{"2,1 SPREADSHEET_ERROR", "3,2 SPREADSHEET_ERROR"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := files.Read(c.text, files.Choice{Types: c.types})
			if s := said(got); !slices.Equal(s, c.want) || got.Count != len(c.want) {
				t.Errorf("%q (%d), want %q", s, got.Count, c.want)
			}
			if got.Content.Rows != nil {
				t.Error("rows of a text that is refused")
			}
		})
	}
	most := files.Read("a\n"+strings.Repeat("1\n", direct.MaxFileRows), files.Choice{})
	if most.Count != 0 || len(most.Content.Rows) != direct.MaxFileRows || !most.Content.Valid() {
		t.Error("the most rows a file may have:", said(most))
	}
	many := files.Read("a\n"+strings.Repeat("#N/A\n", 150), files.Choice{})
	if len(many.Problems) != 100 || many.Count != 150 {
		t.Errorf("%d of %d problems", len(many.Problems), many.Count)
	}
}

// Whatever the text is, what is read of it is what a store takes, and reading what was read again changes nothing.
func FuzzRead(f *testing.F) {
	for _, s := range []string{"a\tb\n1\t2026/1/2\n", "a,b\n\"x\"\"\",1.50\n", "a\n\"", "\ufeff\"a\nb\"\t\t\n1\t\t2\n", "a\n1,000\n-0.0\n", "a\n2026-01-01 1:02+08:00\n", "a\r\n\u3000\r\n合计\r\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		got := files.Read(text, files.Choice{})
		if (got.Count == 0) != (len(got.Content.Rows) > 0) || got.Count > 0 && len(got.Problems) == 0 {
			t.Fatalf("%d problems and %d rows", got.Count, len(got.Content.Rows))
		}
		if got.Count > 0 {
			return
		}
		if !got.Content.Valid() {
			t.Fatalf("a store does not take\n%s", shown(got))
		}
		var b strings.Builder
		write := func(s string, last bool) {
			b.WriteString(`"` + strings.ReplaceAll(s, `"`, `""`) + `"`)
			b.WriteString(map[bool]string{false: "\t", true: "\n"}[last])
		}
		types := map[string]direct.Family{}
		wide := len(got.Content.Columns)
		for i, c := range got.Content.Columns {
			write(c.Name, i == wide-1)
			types[c.Name] = c.Family
		}
		rows := 0
		for _, row := range got.Content.Rows {
			for i, c := range row {
				s := ""
				if c != nil {
					s = *c
				}
				write(s, i == wide-1)
			}
			rows++
		}
		if wide == 1 {
			return // one column is written without a tab, and would be read by its commas
		}
		again := files.Read(b.String(), files.Choice{Types: types})
		if again.Count > 0 || shown(again) != shown(got) || len(again.Content.Rows) != rows {
			t.Fatalf("read again\n%s\n%q\nwas\n%s", shown(again), said(again), shown(got))
		}
	})
}

// The time a text takes grows with its length and no faster, whatever is in it: a person's largest text must not hold a processor for minutes.
func TestTheLargestTextIsReadInItsLength(t *testing.T) {
	const size = 1 << 20
	for name, text := range map[string]string{
		"quoted names":              strings.Repeat(`"a",`, size/4),
		"names that open a quote":   strings.Repeat("\"a\t", size/3),
		"quotes that never close":   `"` + strings.Repeat(`,""`, size/3),
		"empty lines first":         strings.Repeat("\n", size),
		"empty names over lines":    "a" + strings.Repeat("\t", size/2) + strings.Repeat("\n", size/2),
		"empty names over one row":  "a" + strings.Repeat("\t", size/2) + "\n1" + strings.Repeat("\t", size/2),
		"lines of spaces":           strings.Repeat(" \n", size/2),
		"one column of many values": "a\n" + strings.Repeat("1\n", size/2),
		"one long value":            "a\n" + strings.Repeat("1", size),
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			go func() { defer close(done); files.Read(text, files.Choice{}) }()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("a text of 1 MiB is still being read after 20 seconds")
			}
		})
	}
}

// A text that is refused says which columns it has all the same, so that a page can go on asking for their types.
func TestARefusedTextNamesItsColumns(t *testing.T) {
	for text, why := range map[string]files.Choice{"a\tb\n1\t2\t3\n": {}, "a\tb\n1\t2\n": {Types: family("c", "integer")}, "a\tb\n#N/A\t2\n": {}} {
		got := files.Read(text, why)
		if got.Count == 0 || len(got.Content.Rows) != 0 || len(got.Content.Columns) != 2 || got.Content.Columns[0].Name != "a" || got.Content.Columns[1].Name != "b" {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestTwoVersionsSideBySide(t *testing.T) {
	read := func(text string) direct.FileContent {
		v := files.Read(text, files.Choice{})
		if v.Count > 0 {
			t.Fatal(said(v))
		}
		return v.Content
	}
	from, to := read("a\tb\nx\t1.5\nx\t1.5\ny\t2\n"), read("a\tb\nz\t\nx\t1.50\ny\t2\n")
	change, ok := files.Compare(from, to)
	// 1.5 and 1.50 are two texts, and a row that is there twice was removed twice.
	if !ok || change.Added != 2 || change.Removed != 2 || *change.AddedRows[0][0] != "z" || change.AddedRows[0][1] != nil || *change.AddedRows[1][1] != "1.50" || *change.RemovedRows[1][1] != "1.5" {
		t.Errorf("%+v %v", change, ok)
	}
	if same, ok := files.Compare(from, from); !ok || same.Added+same.Removed != 0 || same.AddedRows == nil {
		t.Errorf("%+v %v", same, ok)
	}
	// The third of three like rows is one more than two.
	if more, ok := files.Compare(from, read("a\tb\nx\t1.5\nx\t1.5\nx\t1.5\ny\t2\n")); !ok || more.Added != 1 || more.Removed != 0 || *more.AddedRows[0][0] != "x" {
		t.Errorf("%+v %v", more, ok)
	}
	if _, ok := files.Compare(from, read("b\ta\n1\t2\n")); ok {
		t.Error("columns in another order")
	}
	many, ok := files.Compare(from, read("a\tb\n"+strings.Repeat("n\t1\n", 60)))
	if !ok || many.Added != 60 || len(many.AddedRows) != files.MaxChangeRows || many.Removed != 3 {
		t.Errorf("%d %d %d", many.Added, len(many.AddedRows), many.Removed)
	}
	look := files.LookAt(read("a\tb\tc\nx\t-0.1\t9007199254740993\ny\t0.25\t1\n\t\t\nz\t\t-3\n"))
	want := []files.LookColumn{{Name: "a", Type: "string", Family: "string", Filled: 3}, {Name: "b", Type: "decimal(3,2)", Family: "decimal", Filled: 2, Total: "0.15"}, {Name: "c", Type: "string", Family: "string", Filled: 3}}
	if look.Rows != 3 || !slices.Equal(look.Columns, want) {
		t.Errorf("%+v", look)
	}
	whole := files.Read("c\n9007199254740993\n1\n-3\n", files.Choice{Types: family("c", "integer")})
	if got := files.Total(whole.Content, 0); got != "9007199254740991" {
		t.Error(got)
	}
}
