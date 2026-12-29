package main

import (
	"github.com/opentofu/registry-stable/internal/backends/submission"
)

func main() {
	s := submission.Submission{}
	s.Parse()
	s.RunProvider()
}
