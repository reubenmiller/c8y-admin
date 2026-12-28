package main

import "testing"

func TestCheckQuery(t *testing.T) {
	// most of them are from the API documentation
	for _, query := range []string{
		"name eq 'M01'", "$filter=name eq 'M01'", "$orderby=id asc", "$filter= $orderby=name", "$filter=name eq 'M01' $orderby=id",
		"$filter=(has(c8y_IsDeviceGroup) and (name eq '*o''neil (1)*' or _id eq '12')) $orderby=name",
		"not has(c8y_IsDevice)", "(p1 eq 1) and (p2 eq 5 or p2 eq 6)", "bygroupid(12,23)", "c8y_Position.lng lt 16.5d",
	} {
		if err := checkQuery(query); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
	for _, query := range []string{
		"$filter=($filter=has(c8y_IsDeviceGroup)) $orderby=name", "$filter=", "name eq 'a", "(name eq 'a'", "name eq 'a')",
		"name eq a", "name is 'a'", "name eq 'a' and", "size(a)", "name eq 'a' $orderby=", "has(a",
	} {
		if checkQuery(query) == nil {
			t.Errorf("%s is accepted", query)
		}
	}
}
