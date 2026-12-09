package spec

import _ "embed"

//go:embed grader-output.md
var GraderDoc string

//go:embed grader-output.schema.json
var GraderSchema []byte
