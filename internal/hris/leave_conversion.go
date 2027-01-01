package hris

import (
	"context"
	"net/url"
	"time"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// LeaveConversionsPath is where leave is converted into salary.
const LeaveConversionsPath = "/v1/salary/leave-conversions"

// LeaveConversion is leave converted into a month's salary.
type LeaveConversion struct {
	ID               int64     `json:"id"`
	EmployeeID       int64     `json:"employeeID"`
	AttendanceTypeID int64     `json:"attendanceTypeID"`
	Days             int       `json:"days"`
	SnapshotID       *int64    `json:"snapshotID"`
	CreatedByName    string    `json:"createdByName"`
	CreatedAt        time.Time `json:"createdAt"`
}

// LeaveConversionsMonth is a month's convertible leave and conversions.
type LeaveConversionsMonth struct {
	Candidates []struct {
		EmployeeID     int64 `json:"employeeID"`
		AttendanceType struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"attendanceType"`
		RemainingDays      int    `json:"remainingDays"`
		CreditedAfterMonth int    `json:"creditedAfterMonth"`
		ConvertibleDays    int    `json:"convertibleDays"`
		ShiftFee           string `json:"shiftFee"`
		SnapshotID         *int64 `json:"snapshotID"`
	} `json:"candidates"`
	Conversions []LeaveConversion `json:"conversions"`
}

// TypeNames are the leave types' names by ID.
func (m LeaveConversionsMonth) TypeNames() map[int64]string {
	names := map[int64]string{}
	for _, c := range m.Candidates {
		names[c.AttendanceType.ID] = c.AttendanceType.Name
	}
	return names
}

// LeaveConversions reads month's (YYYY-MM).
func LeaveConversions(ctx context.Context, g mcpserver.Getter, caller mcpserver.Caller, month string) (LeaveConversionsMonth, error) {
	var m LeaveConversionsMonth
	_, err := g.Get(ctx, caller, LeaveConversionsPath, url.Values{"month": {month}}, &m)
	return m, err
}
