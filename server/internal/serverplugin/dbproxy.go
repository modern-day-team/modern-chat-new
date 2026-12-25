package serverplugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"vitess.io/vitess/go/vt/sqlparser"
)

// db.read 能力的默认值与硬上限。
const (
	// DBDefaultMaxRows 是 db.query 未指定 maxRows 时的默认返回行数上限。
	DBDefaultMaxRows = 200
	// DBMaxRowsHardLimit 是任何插件都无法突破的行数硬上限。
	DBMaxRowsHardLimit = 500
	// DBDefaultTimeout 是 db.query 未指定 timeoutMs 时的默认超时。
	DBDefaultTimeout = 3 * time.Second
	// DBTimeoutHardLimit 是任何插件都无法突破的超时硬上限。
	DBTimeoutHardLimit = 5 * time.Second
	// DBMaxResultBytes 是单次查询返回数据的字节上限：
	// 行数上限挡不住「一行里塞 10MB 文本」这种返回，必须再按字节封顶。
	DBMaxResultBytes = 512 * 1024
)

// DBConfig 声明 db.read 能力可访问的数据库范围。
// 默认拒绝：没有显式声明 tables 的插件拿不到任何表的访问权。
type DBConfig struct {
	// Tables 是本插件允许读取的表白名单（大小写不敏感）。
	// 表名可带库名前缀（如 db.messages），此时必须与查询中的限定名完全一致。
	Tables []string `json:"tables"`
	// MaxRows 是单次查询返回的最大行数；0 表示使用默认值。
	MaxRows int `json:"maxRows,omitempty"`
	// TimeoutMs 是单次查询的超时毫秒数；0 表示使用默认值。
	TimeoutMs int `json:"timeoutMs,omitempty"`
}

// EffectiveMaxRows 返回生效的行数上限（受硬上限约束）。
func (c *DBConfig) EffectiveMaxRows() int {
	if c == nil || c.MaxRows <= 0 {
		return DBDefaultMaxRows
	}
	if c.MaxRows > DBMaxRowsHardLimit {
		return DBMaxRowsHardLimit
	}
	return c.MaxRows
}

// EffectiveTimeout 返回生效的超时时间（受硬上限约束）。
func (c *DBConfig) EffectiveTimeout() time.Duration {
	if c == nil || c.TimeoutMs <= 0 {
		return DBDefaultTimeout
	}
	d := time.Duration(c.TimeoutMs) * time.Millisecond
	if d > DBTimeoutHardLimit {
		return DBTimeoutHardLimit
	}
	return d
}

// tableSet 返回小写的表白名单集合。
func (c *DBConfig) tableSet() map[string]bool {
	if c == nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(c.Tables))
	for _, t := range c.Tables {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		out[strings.ToLower(t)] = true
	}
	return out
}

// DBQueryRequest 是 db.query 的入参。
type DBQueryRequest struct {
	SQL    string        `json:"sql"`
	Params []interface{} `json:"params,omitempty"`
}

// DBQueryResponse 是 db.query 的返回值。
type DBQueryResponse struct {
	Columns []string                 `json:"columns"`
	Rows    []map[string]interface{} `json:"rows"`
	Count   int                      `json:"count"`
	// Truncated 表示结果因超过行数或字节上限而被截断。
	Truncated bool `json:"truncated,omitempty"`
}

// 禁止出现在 SQL 里的注释与语句分隔符。
// 语法解析器已能拒绝多语句，这里再做一层纵深防御：
// 注释可以隐藏关键字，分号可以堆叠语句，两者一律拒绝。
var dbForbiddenSQL = regexp.MustCompile(`(?s)/\*|\*/|--|#|;`)

// parsedSQL 是一次 SQL 语法解析的结果。
type parsedSQL struct {
	// tables 是语法树里引用的全部表名（去重，保留库名前缀）。
	tables []string
}

// tableCollector 递归遍历语法树收集表名，自带 CTE 作用域栈。
//
// 表达式内部（ValTuple / ConvertExpr / 函数参数等）用 sqlparser.Walk 遍历，
// 因为表达式节点类型太多，手写 switch 会漏；表与 SELECT 层级用自写递归，
// 因为「CTE 名字只在它所在的作用域内可见」这一规则 Walk 表达不了。
type tableCollector struct {
	seen map[string]bool
	out  []string
	// cteStack 是作用域栈：每一层保存该层可见的 CTE 名字。
	cteStack []map[string]bool
	// rejected 记录遍历途中发现的只读违规（INTO / 锁定读），最后统一返回。
	rejected error
}

// visibleCTE 判断名字在当前作用域是否可见。
func (c *tableCollector) visibleCTE(name string) bool {
	for _, scope := range c.cteStack {
		if scope[name] {
			return true
		}
	}
	return false
}

func (c *tableCollector) add(name string) {
	name = strings.ToLower(strings.TrimSpace(name))
	// dual 是 MySQL 的虚拟表（没有 FROM 的 SELECT 会被解析器注入），不是业务表。
	if name == "dual" || name == "" || c.seen[name] {
		return
	}
	c.seen[name] = true
	c.out = append(c.out, name)
}

// collectSelect 遍历一条 SELECT（含其 CTE 与子查询）。
func (c *tableCollector) collectSelect(st *sqlparser.Select) {
	if st == nil {
		return
	}
	// 每一层 SELECT 都要做只读校验：CTE 体、派生表、子查询里的
	// SELECT ... INTO / FOR UPDATE 一样是违规。
	if c.rejected == nil {
		c.rejected = checkSelectReadOnly(st)
	}
	// 逐条处理 CTE：定义体内只能看见「之前已声明的 CTE」（外加仅当
	// WITH RECURSIVE 时才看得见自己）。否则 `WITH secrets AS (SELECT *
	// FROM secrets) SELECT * FROM secrets` 里定义体内的 secrets 会被误当作
	// 派生表而跳过，真实表就被漏收集、白名单被绕过。
	if st.With != nil {
		prefix := map[string]bool{}
		for _, cte := range st.With.CTEs {
			name := strings.ToLower(cte.ID.String())
			bodyScope := make(map[string]bool, len(prefix)+1)
			for k, v := range prefix {
				bodyScope[k] = v
			}
			if st.With.Recursive {
				bodyScope[name] = true
			}
			c.cteStack = append(c.cteStack, bodyScope)
			switch sub := cte.Subquery.(type) {
			case *sqlparser.Select:
				c.collectSelect(sub)
			case *sqlparser.Union:
				c.collectUnion(sub)
			}
			c.cteStack = c.cteStack[:len(c.cteStack)-1]
			prefix[name] = true
		}
		// 主查询作用域：本层声明的全部 CTE 都可见。
		full := make(map[string]bool, len(prefix))
		for k, v := range prefix {
			full[k] = v
		}
		c.cteStack = append(c.cteStack, full)
		defer func() { c.cteStack = c.cteStack[:len(c.cteStack)-1] }()
	}
	c.collectTableExprs(st.From)
	if st.SelectExprs != nil {
		c.collectSelectExprs(*st.SelectExprs)
	}
	c.collectWhere(st.Where)
	if st.GroupBy != nil {
		c.collectSelects(*st.GroupBy, st.Having, st.OrderBy)
	} else {
		c.collectSelects(sqlparser.GroupBy{}, st.Having, st.OrderBy)
	}
}

// collectUnion 遍历 UNION 的各分支与 ORDER BY。
func (c *tableCollector) collectUnion(u *sqlparser.Union) {
	if u == nil {
		return
	}
	// Union 节点自身也可能带 INTO / 锁定读（例如嵌在派生表里的 UNION），
	// 顶层 parseReadOnlySQL 只检查了最外层的 Union，这里补齐每一层。
	if c.rejected == nil {
		if u.Into != nil {
			c.rejected = errors.New("db.query rejects SELECT ... INTO")
		} else if u.Lock != sqlparser.NoLock {
			c.rejected = errors.New("db.query rejects locking reads")
		}
	}
	// UNION 顶层的 WITH 同样按「定义体只能看见之前声明的 CTE」处理，
	// 非递归 CTE 定义体内的同名表必须被当作真实表收集。
	if u.With != nil {
		prefix := map[string]bool{}
		for _, cte := range u.With.CTEs {
			name := strings.ToLower(cte.ID.String())
			bodyScope := make(map[string]bool, len(prefix)+1)
			for k, v := range prefix {
				bodyScope[k] = v
			}
			if u.With.Recursive {
				bodyScope[name] = true
			}
			c.cteStack = append(c.cteStack, bodyScope)
			switch sub := cte.Subquery.(type) {
			case *sqlparser.Select:
				c.collectSelect(sub)
			case *sqlparser.Union:
				c.collectUnion(sub)
			}
			c.cteStack = c.cteStack[:len(c.cteStack)-1]
			prefix[name] = true
		}
		full := make(map[string]bool, len(prefix))
		for k, v := range prefix {
			full[k] = v
		}
		c.cteStack = append(c.cteStack, full)
		defer func() { c.cteStack = c.cteStack[:len(c.cteStack)-1] }()
	}
	collectBranch := func(b sqlparser.TableStatement) {
		switch x := b.(type) {
		case *sqlparser.Select:
			c.collectSelect(x)
		case *sqlparser.Union:
			c.collectUnion(x)
		}
	}
	collectBranch(u.Left)
	collectBranch(u.Right)
	// UNION 的 ORDER BY 里也能藏子查询。
	for _, ob := range u.OrderBy {
		c.collectExpr(ob.Expr)
	}
}

// collectTableExprs 遍历 FROM 里的表表达式。
func (c *tableCollector) collectTableExprs(exprs sqlparser.TableExprs) {
	for _, expr := range exprs {
		switch e := expr.(type) {
		case *sqlparser.AliasedTableExpr:
			c.collectAliased(e)
		case *sqlparser.ParenTableExpr:
			c.collectTableExprs(e.Exprs)
		case *sqlparser.JoinTableExpr:
			c.collectTableExprs(sqlparser.TableExprs{e.LeftExpr, e.RightExpr})
			// JOIN ... ON 的条件里可以藏子查询（ON c.id = (SELECT ...)），必须遍历。
			if e.Condition.On != nil {
				c.collectExpr(e.Condition.On)
			}
		}
	}
}

// collectAliased 处理一个带别名的表引用。
func (c *tableCollector) collectAliased(e *sqlparser.AliasedTableExpr) {
	switch t := e.Expr.(type) {
	case sqlparser.TableName:
		base := strings.ToLower(t.Name.String())
		name := base
		if !t.Qualifier.IsEmpty() {
			name = strings.ToLower(t.Qualifier.String() + "." + t.Name.String())
		}
		// CTE 名字在当前作用域可见时，这是派生表而不是真实表。
		// 注意：限定名（db.t）必须整体与 CTE 名匹配，不能只看 base 段，
		// 否则 WITH messages AS (...) SELECT * FROM secrets.messages 会被误判为派生表。
		if c.visibleCTE(name) || (t.Qualifier.IsEmpty() && c.visibleCTE(base)) {
			return
		}
		c.add(name)
	case *sqlparser.DerivedTable:
		switch sub := t.Select.(type) {
		case *sqlparser.Select:
			c.collectSelect(sub)
		case *sqlparser.Union:
			c.collectUnion(sub)
		}
	}
}

// collectSelectExprs 收集 SELECT 列表里的子查询。
func (c *tableCollector) collectSelectExprs(exprs sqlparser.SelectExprs) {
	for _, expr := range exprs.Exprs {
		if ae, ok := expr.(*sqlparser.AliasedExpr); ok {
			c.collectExpr(ae.Expr)
		}
	}
}

// collectExpr 收集表达式里的子查询。
//
// 用 sqlparser.Walk 而不是手写类型 switch：表达式节点类型非常多
// （ValTuple / ConvertExpr / CollateExpr / IntervalExpr ...），手写 switch
// 一旦漏掉某个类型，它里面的子查询就会被跳过、表名就抓不到。
func (c *tableCollector) collectExpr(expr sqlparser.Expr) {
	if expr == nil {
		return
	}
	_ = sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		switch n := node.(type) {
		case *sqlparser.FuncExpr:
			// 危险函数（LOAD_FILE / SLEEP / BENCHMARK ...）不查表也能读文件或拖垮库。
			if dbForbiddenFuncs[strings.ToLower(n.Name.String())] {
				c.rejected = fmt.Errorf("db.query rejects function %s", n.Name.String())
				return false, nil
			}
		case *sqlparser.Subquery:
			switch sub := n.Select.(type) {
			case *sqlparser.Select:
				c.collectSelect(sub)
			case *sqlparser.Union:
				c.collectUnion(sub)
			}
			// 子查询内部已由 collectSelect / collectUnion 处理，
			// 不再让 Walk 下钻（否则子查询里的表会被算进当前作用域）。
			return false, nil
		}
		return true, nil
	}, expr)
}

// collectWhere 收集 WHERE 子句里的子查询。
func (c *tableCollector) collectWhere(where *sqlparser.Where) {
	if where == nil {
		return
	}
	c.collectExpr(where.Expr)
}

// collectSelects 收集 GROUP BY / HAVING / ORDER BY 里的子查询。
func (c *tableCollector) collectSelects(groupBy sqlparser.GroupBy, having *sqlparser.Where, orderBy sqlparser.OrderBy) {
	for _, gb := range groupBy.Exprs {
		c.collectExpr(gb)
	}
	if having != nil {
		c.collectExpr(having.Expr)
	}
	for _, ob := range orderBy {
		c.collectExpr(ob.Expr)
	}
}

// stripSQLStringLiterals 把 SQL 里单引号/双引号字符串字面量与反引号标识符的内容
// 替换掉，用于检测注释符/分号等「结构性」标记：
// 字符串字面量或反引号标识符里出现的 -- 或 ; 不应被误判为注释或语句分隔符。
func stripSQLStringLiterals(sqlText string) string {
	var b strings.Builder
	b.Grow(len(sqlText))
	var quote byte
	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]
		if quote != 0 {
			if c == '\\' && quote != '`' && i+1 < len(sqlText) {
				i++
				continue
			}
			if c == quote {
				quote = 0
				b.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			b.WriteByte(c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// 危险函数黑名单：这些函数不需要任何表就能读文件或写文件/执行系统命令，
// 只靠「只读 SELECT」的结构判断挡不住，必须按函数名显式拒绝。
var dbForbiddenFuncs = map[string]bool{
	"load_file": true, "sys_exec": true, "sys_eval": true,
	"benchmark": true, "sleep": true, "get_lock": true, "release_lock": true,
	"master_pos_wait": true, "source_pos_wait": true,
}

// parseReadOnlySQL 用真实的 SQL 解析器判断语句是否只读，并提取它引用的所有表。
//
// 设计要点：
//   - 只允许单条语句，且顶层必须是 SELECT / UNION / EXPLAIN SELECT。
//   - 写语句（INSERT / UPDATE / DELETE / DDL / SET / PRAGMA 等）在语法层面
//     被整体拒绝，不依赖关键字黑名单。
//   - 表名从语法树里提取，子查询 / JOIN / 派生表 / 逗号多表都不会漏。
//   - CTE 名字按作用域解析：内层 CTE 不能遮蔽外层的真实表。
//   - 解析失败直接拒绝（宁可误拒也不放过未知语法）。
func parseReadOnlySQL(sqlText string) (parsedSQL, error) {
	p, err := sqlparser.New(sqlparser.Options{})
	if err != nil {
		return parsedSQL{}, fmt.Errorf("db.query parser init failed: %w", err)
	}
	stmt, err := p.Parse(sqlText)
	if err != nil {
		return parsedSQL{}, fmt.Errorf("db.query rejected: %w", err)
	}

	collector := &tableCollector{seen: map[string]bool{}}
	switch st := stmt.(type) {
	case *sqlparser.Select:
		if err := checkSelectReadOnly(st); err != nil {
			return parsedSQL{}, err
		}
		collector.collectSelect(st)
	case *sqlparser.Union:
		if st.Into != nil {
			return parsedSQL{}, errors.New("db.query rejects SELECT ... INTO")
		}
		if st.Lock != sqlparser.NoLock {
			return parsedSQL{}, errors.New("db.query rejects locking reads")
		}
		collector.collectUnion(st)
	case *sqlparser.ExplainStmt:
		// 只允许 EXPLAIN SELECT：EXPLAIN tbl 走 ExplainTab 节点被顶层白名单挡下；
		// EXPLAIN DELETE / INSERT 等会触达写语句，必须拒绝。
		sel, ok := st.Statement.(*sqlparser.Select)
		if !ok {
			return parsedSQL{}, fmt.Errorf("db.query only accepts EXPLAIN SELECT, got %T", st.Statement)
		}
		if err := checkSelectReadOnly(sel); err != nil {
			return parsedSQL{}, err
		}
		collector.collectSelect(sel)
	default:
		return parsedSQL{}, fmt.Errorf("db.query only accepts read-only statements, got %T", stmt)
	}
	if collector.rejected != nil {
		return parsedSQL{}, collector.rejected
	}
	return parsedSQL{tables: collector.out}, nil
}

// checkSelectReadOnly 校验 SELECT 语句本身是纯只读：
// 不写文件/变量（INTO）、不加锁（FOR UPDATE / LOCK IN SHARE MODE）。
func checkSelectReadOnly(st *sqlparser.Select) error {
	if st == nil {
		return errors.New("db.query requires a select statement")
	}
	if st.Into != nil {
		return errors.New("db.query rejects SELECT ... INTO")
	}
	if st.Lock != sqlparser.NoLock {
		return errors.New("db.query rejects locking reads")
	}
	return nil
}

// DBProxy 为服务端插件提供受控的只读数据库访问。
type DBProxy struct {
	db      *sql.DB
	allow   *regexp.Regexp
	maxRow  int
	timeout time.Duration
	tables  map[string]bool
}

// NewDBProxy 构造只读数据库代理。
// db 必须由独立只读账号的连接池提供（账号仅具备 SELECT 权限），
// tables 为插件自身声明并已通过站长白名单的表白名单。
func NewDBProxy(db *sql.DB, allow *regexp.Regexp, maxRow int, timeout time.Duration, tables []string) *DBProxy {
	if maxRow <= 0 || maxRow > DBMaxRowsHardLimit {
		maxRow = DBMaxRowsHardLimit
	}
	if timeout <= 0 || timeout > DBTimeoutHardLimit {
		timeout = DBTimeoutHardLimit
	}
	set := make(map[string]bool, len(tables))
	for _, t := range tables {
		t = strings.TrimSpace(strings.ToLower(t))
		if t != "" {
			set[t] = true
		}
	}
	return &DBProxy{db: db, allow: allow, maxRow: maxRow, timeout: timeout, tables: set}
}

// ErrDBNotGranted 表示插件没有获得 db.read 能力。
var ErrDBNotGranted = errors.New("db.read capability not granted")

// ErrDBTableDenied 表示查询引用了白名单之外的表。
var ErrDBTableDenied = errors.New("db.query table not allowed")

// Query 执行一次受控只读查询。
func (p *DBProxy) Query(ctx context.Context, req DBQueryRequest) (DBQueryResponse, error) {
	if p == nil {
		return DBQueryResponse{}, ErrDBNotGranted
	}
	sqlText := strings.TrimSpace(req.SQL)
	if sqlText == "" {
		return DBQueryResponse{}, errors.New("db.query requires sql")
	}
	// 注释与分号只在字符串字面量之外才算违规：'a--b' 这种普通数据不应被误拒。
	if dbForbiddenSQL.MatchString(stripSQLStringLiterals(sqlText)) {
		return DBQueryResponse{}, errors.New("db.query only accepts a single read-only statement without comments")
	}
	parsed, err := parseReadOnlySQL(sqlText)
	if err != nil {
		return DBQueryResponse{}, err
	}
	for _, t := range parsed.tables {
		// 限定名（db.t）必须与插件白名单条目逐字一致：不允许只匹配 base 名，
		// 否则插件可以用另一个库的同名表绕过站长白名单。
		if !p.tables[t] {
			return DBQueryResponse{}, fmt.Errorf("%w: %s", ErrDBTableDenied, t)
		}
		if p.allow != nil && !p.allow.MatchString(t) {
			return DBQueryResponse{}, fmt.Errorf("%w: %s", ErrDBTableDenied, t)
		}
	}
	if p.db == nil {
		return DBQueryResponse{}, ErrDBNotGranted
	}

	queryCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	rows, err := p.db.QueryContext(queryCtx, sqlText, req.Params...)
	if err != nil {
		if errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
			return DBQueryResponse{}, fmt.Errorf("db.query timeout after %s", p.timeout)
		}
		return DBQueryResponse{}, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return DBQueryResponse{}, err
	}
	// 结果集里的列名可能重复（SELECT a.id, b.id），map 会互相覆盖。
	// 这里给重名列加序号后缀，保证每列都能被插件读到。
	keys := uniqueColumnKeys(columns)

	out := DBQueryResponse{Columns: columns, Rows: []map[string]interface{}{}}
	totalBytes := 0
	for rows.Next() {
		if len(out.Rows) >= p.maxRow {
			out.Truncated = true
			break
		}
		values := make([]interface{}, len(columns))
		ptrs := make([]interface{}, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return DBQueryResponse{}, err
		}
		row := make(map[string]interface{}, len(columns))
		for i, c := range columns {
			row[keyOrDefault(keys[i], c)] = normalizeDBValue(values[i])
		}
		// 字节上限必须按「实际 JSON 编码后」的长度计量：字段名的引号与冒号、
		// 每一行重复的字段名、以及字符串里引号/反斜杠/控制字符的转义膨胀，
		// 都会让编码后体积明显大于原始值，只按原始长度算会显著超出上限。
		rowBytes := jsonRowBytes(row)
		if totalBytes+rowBytes > DBMaxResultBytes {
			out.Truncated = true
			break
		}
		totalBytes += rowBytes
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		if errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
			return DBQueryResponse{}, fmt.Errorf("db.query timeout after %s", p.timeout)
		}
		return DBQueryResponse{}, err
	}
	out.Count = len(out.Rows)
	return out, nil
}

// uniqueColumnKeys 给重名/空列生成在 map 中唯一的 key。
// 无重名时 key 就是列名本身，保持对插件的兼容。
func uniqueColumnKeys(columns []string) []string {
	keys := make([]string, len(columns))
	seen := make(map[string]int, len(columns))
	for i, c := range columns {
		key := c
		if key == "" {
			key = "col"
		}
		if n, ok := seen[key]; ok {
			n++
			seen[key] = n
			key = fmt.Sprintf("%s_%d", key, n)
			for {
				if _, dup := seen[key]; !dup {
					seen[key] = 1
					break
				}
				n++
				key = fmt.Sprintf("%s_%d", key, n)
			}
		} else {
			seen[key] = 1
		}
		keys[i] = key
	}
	return keys
}

func keyOrDefault(key, col string) string {
	if key != "" {
		return key
	}
	return col
}

// jsonRowBytes 返回一行数据 JSON 编码后的字节数。
// 编码失败时按一个保守的固定值计，保证不会因为估算失败而放过超限数据。
func jsonRowBytes(row map[string]interface{}) int {
	encoded, err := json.Marshal(row)
	if err != nil {
		return DBMaxResultBytes
	}
	return len(encoded)
}

// normalizeDBValue 把驱动返回的字节切片转成字符串，避免 JSON 编码成 base64。
func normalizeDBValue(v interface{}) interface{} {
	switch t := v.(type) {
	case []byte:
		return string(t)
	case time.Time:
		return t.UTC().Format(time.RFC3339)
	default:
		return v
	}
}
