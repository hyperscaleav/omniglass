package storage

// ExportSystemLinesSQL is a system's lines read with every member admitted, as
// ListSystemLogs builds it, for the plan test.
func ExportSystemLinesSQL() string {
	page := ` order by ` + logArrival + ` desc, id desc limit 200`
	return `select * from ` + systemLinesSQL("true", page) + ` log_line` + page
}
