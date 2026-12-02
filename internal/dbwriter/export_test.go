package dbwriter

import "time"

// SetStatementTimeout lets a test shorten the server-side statement timeout.
func (w *Writer) SetStatementTimeout(d time.Duration) { w.stmtTimeout = d }
