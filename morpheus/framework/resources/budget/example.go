// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
)

//go:generate ../../../../bin/render -out examples/resources/morpheus_budget/example.tf example.tf.tmpl Name "Q1 Cloud Budget" Description "First quarter cloud spending budget" Year "2025" Interval "year" Costs "120000" Scope "account" Enabled "true"

func RenderBudgetConfig(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()

	defaults := map[string]string{
		"Name":        "Q1 Cloud Budget",
		"Description": "First quarter cloud spending budget",
		"Year":        "2025",
		"Interval":    "year",
		"Costs":       "120000",
		"Scope":       "account",
		"Enabled":     "true",
	}

	for key, value := range overrides {
		defaults[key] = value
	}

	var args []string
	for key, value := range defaults {
		args = append(args, key, value)
	}

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("unable to get current file path")
	}
	dir := filepath.Dir(filename)
	templatePath := filepath.Join(dir, "example.tf.tmpl")

	return testhelpers.RenderExample(
		t,
		templatePath,
		args...,
	)
}
