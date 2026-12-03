package red

import "fmt"

func printTo(a Appender) error { _, err := fmt.Fprintf(a.f, "x"); return err }
