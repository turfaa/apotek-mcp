package hris

import (
	"context"
	"fmt"
	"strconv"

	"github.com/turfaa/apotek-mcp/internal/mcpserver"
)

// Employee is who did something, as letters and logs name them.
type Employee struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"isActive"`
}

// EmployeeByID reads one employee, with a clear error for an unknown ID.
func EmployeeByID(ctx context.Context, g mcpserver.Getter, caller mcpserver.Caller, id int64) (Employee, error) {
	if id <= 0 {
		return Employee{}, mcpserver.UserError{Message: "Give the employee's id (get_employees lists them)."}
	}
	var e Employee
	if _, err := g.Get(ctx, caller, "/v1/employees/"+strconv.FormatInt(id, 10), nil, &e); err != nil {
		return Employee{}, fmt.Errorf("employee %d: %w", id, err)
	}
	return e, nil
}
