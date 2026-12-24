package schoolprofile

// FloatFormat is Django's |floatformat:n, for the pages of other packages
// that show the same scores.
func FloatFormat(x float64, places int) string { return floatformat(x, places) }
