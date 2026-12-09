package store

import "time"

// FilterOperator identifies a supported predicate comparison operator.
type FilterOperator string

const (
	OpEq          FilterOperator = "eq"
	OpNeq         FilterOperator = "neq"
	OpContains    FilterOperator = "c"
	OpNotContains FilterOperator = "dnc"
	OpStartsWith  FilterOperator = "sw"
	OpEndsWith    FilterOperator = "ew"
	OpRegex       FilterOperator = "re"
	OpNotRegex    FilterOperator = "nre"
	OpSet         FilterOperator = "s"
	OpNotSet      FilterOperator = "ns"
	OpTrue        FilterOperator = "t"
	OpFalse       FilterOperator = "f"
	OpGT          FilterOperator = "gt"
	OpLT          FilterOperator = "lt"
	OpGTE         FilterOperator = "gte"
	OpLTE         FilterOperator = "lte"
	OpBefore      FilterOperator = "bf"
	OpAfter       FilterOperator = "af"
)

var validFilterOperators = map[FilterOperator]bool{
	OpEq:          true,
	OpNeq:         true,
	OpContains:    true,
	OpNotContains: true,
	OpStartsWith:  true,
	OpEndsWith:    true,
	OpRegex:       true,
	OpNotRegex:    true,
	OpSet:         true,
	OpNotSet:      true,
	OpTrue:        true,
	OpFalse:       true,
	OpGT:          true,
	OpLT:          true,
	OpGTE:         true,
	OpLTE:         true,
	OpBefore:      true,
	OpAfter:       true,
}

// IsValidFilterOperator reports whether op is a known FilterOperator.
func IsValidFilterOperator(op FilterOperator) bool {
	return validFilterOperators[op]
}

// FilterPredicate represents a single field-level analytics filter predicate.
type FilterPredicate struct {
	Field    string
	Operator FilterOperator
	Value    string
}

// PropertyFilterPredicate filters against typed dynamic event_data or session_data properties.
type PropertyFilterPredicate struct {
	Scope    string // "event" or "session"
	Key      string
	DataType int16
	Operator FilterOperator
	Value    string
}

// ResolvedCohortFilter carries a resolved cohort time window, predicates, and qualifying action.
type ResolvedCohortFilter struct {
	StartAt     time.Time
	EndAt       time.Time
	Match       string
	Predicates  []FilterPredicate
	ActionType  string // "path" or "event"
	ActionValue string
}

// eventMetricSet contains all 16 event-level metric types supported by Umami v3.5.1.
var eventMetricSet = map[string]bool{
	"path":        true,
	"fullPath":    true,
	"entry":       true,
	"exit":        true,
	"referrer":    true,
	"domain":      true,
	"title":       true,
	"query":       true,
	"event":       true,
	"tag":         true,
	"hostname":    true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
}

// sessionMetricSet contains all 9 session-level metric types supported by Umami v3.5.1.
var sessionMetricSet = map[string]bool{
	"browser":    true,
	"os":         true,
	"device":     true,
	"screen":     true,
	"language":   true,
	"country":    true,
	"city":       true,
	"region":     true,
	"distinctId": true,
}

// valueFieldSet contains the 20 filterable fields supported by GetValues.
var valueFieldSet = map[string]bool{
	"path":        true,
	"referrer":    true,
	"title":       true,
	"query":       true,
	"tag":         true,
	"hostname":    true,
	"event":       true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
	"os":          true,
	"browser":     true,
	"device":      true,
	"country":     true,
	"region":      true,
	"city":        true,
	"distinctId":  true,
	"language":    true,
}

// filterFieldSet contains all 25 filterable column dimensions supported by filter_builder.
var filterFieldSet = map[string]bool{
	"path":        true,
	"entry":       true,
	"exit":        true,
	"referrer":    true,
	"domain":      true,
	"hostname":    true,
	"title":       true,
	"query":       true,
	"event":       true,
	"tag":         true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
	"eventType":   true,
	"browser":     true,
	"os":          true,
	"device":      true,
	"screen":      true,
	"language":    true,
	"country":     true,
	"region":      true,
	"city":        true,
	"distinctId":  true,
}

// IsEventMetric reports whether metricType is one of the 16 event metric types.
func IsEventMetric(metricType string) bool {
	return eventMetricSet[metricType]
}

// IsSessionMetric reports whether metricType is one of the 9 session metric types.
func IsSessionMetric(metricType string) bool {
	return sessionMetricSet[metricType]
}

// IsValidMetricType reports whether metricType is one of the 26 supported metric types.
func IsValidMetricType(metricType string) bool {
	return metricType == "channel" || eventMetricSet[metricType] || sessionMetricSet[metricType]
}

// IsValidValueField reports whether field is valid for GetValues queries.
func IsValidValueField(field string) bool {
	return valueFieldSet[field]
}

// IsValidFilterField reports whether field is one of the 25 supported filter predicate dimensions.
func IsValidFilterField(field string) bool {
	return filterFieldSet[field]
}
