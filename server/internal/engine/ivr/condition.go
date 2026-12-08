package ivr

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

type conditionData struct {
	Variable       string `json:"variable"`
	CustomVariable string `json:"customVariable"`
	Operator       string `json:"operator"`
	Value          string `json:"value"`
	IgnoreCase     bool   `json:"ignoreCase"`
}

// evaluate tests a condition at now; hours is the business-hours status,
// read only by the business_hours and holiday variables.
func evaluate(c conditionData, s *State, now time.Time, hours func() BusinessHours) bool {
	var subject string
	switch c.Variable {
	case "caller_id":
		subject = s.Call.Caller
	case "dialed_number":
		subject = s.Call.Dialed
	case "last_digit":
		subject = s.Vars["last_digit"]
	case "digits":
		subject = s.Vars["digits"]
	case "time_of_day":
		subject = strconv.Itoa(now.Hour())
	case "day_of_week":
		subject = strconv.Itoa(int(now.Weekday()))
	case "business_hours":
		subject = string(hours())
	case "holiday":
		subject = strconv.FormatBool(hours() == Holiday)
	case "custom":
		subject = s.Vars[c.CustomVariable]
	default:
		return false
	}

	a, b := subject, c.Value
	if c.IgnoreCase {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	switch c.Operator {
	case "eq":
		return a == b
	case "neq":
		return a != b
	case "contains":
		return strings.Contains(a, b)
	case "starts_with":
		return strings.HasPrefix(a, b)
	case "ends_with":
		return strings.HasSuffix(a, b)
	case "regex":
		expr := c.Value
		if c.IgnoreCase {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		return err == nil && re.MatchString(subject)
	case "in_range":
		lo, hi, ok := strings.Cut(c.Value, ",")
		if !ok {
			return false
		}
		n, err1 := strconv.ParseFloat(strings.TrimSpace(subject), 64)
		min, err2 := strconv.ParseFloat(strings.TrimSpace(lo), 64)
		max, err3 := strconv.ParseFloat(strings.TrimSpace(hi), 64)
		return err1 == nil && err2 == nil && err3 == nil && n >= min && n <= max
	}
	return false
}
