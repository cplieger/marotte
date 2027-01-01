package marotte

import "github.com/cplieger/go/health/v2"

// Conditions are what is wrong with marotte itself now, as GET /api/conditions answers them.
type Conditions struct {
	Conditions []Condition `json:"conditions"`
}

// Condition is one thing that is wrong, or that will be. The page words its code.
type Condition struct {
	// Code is the kind, ID the one of it: the file of the store, the folder or the job.
	Code string `json:"code"`
	ID   string `json:"id"`
	// Level is "problem" or "warning".
	Level string `json:"level"`
	// Since is in unix ms.
	Since int64 `json:"since"`
}

// ConditionsOf takes the facts off: a path is for the log alone.
func ConditionsOf(all []health.Condition) Conditions {
	out := Conditions{Conditions: make([]Condition, len(all))}
	for i, c := range all {
		out.Conditions[i] = Condition{Code: c.Code, ID: c.ID, Level: string(c.Level), Since: c.Since.UnixMilli()}
	}
	return out
}
