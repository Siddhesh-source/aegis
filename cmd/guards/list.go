package main

const (
	boundFile = "internal/bound/bound.go"
	loadFile  = "internal/load/load.go"
	repoFile  = "cmd/repocheck/repository.go"
)

var guards = []guard{
	{"the bound checker finds one request too many", boundFile,
		"limit.less(excess) && worst", "limit.plus(limit).less(excess) && worst", "TestRate", ""},
	{"the bound checker starts anew only when a stretch gains nothing", boundFile,
		"excess = excess.minus(passed)", "excess = wide{}", "TestAgainstEveryStretch", ""},
	{"the bound checker does not overflow", boundFile,
		"return wide{hi, lo}\n}\n\nfunc (a wide) plus", "return wide{hi * 0, lo}\n}\n\nfunc (a wide) plus", "TestLargeNumbers", ""},
	{"admissions exactly one window apart are separate", boundFile,
		"admissions[first].At >= r.Window", "admissions[first].At > r.Window", "TestRolling", ""},
	{"windows before the offset are counted down", boundFile,
		"a%b != 0 && a < 0", "false", "TestAgainstEveryStretch", ""},
	{"an admission without cost is an error", boundFile,
		"a.Cost <= 0 || ", "", "TestWhatCannotBeJudged", ""},
	{"latency counts from the moment a request was due", loadFile,
		"t.took.add(t.last.Sub(due))", "t.took.add(t.last.Sub(due) - t.late.max)", "TestStoppedServerShowsInTheLatency", ""},
	{"the load rig says when it was late itself", loadFile,
		"t.late.add(time.Since(due))", "t.late.add(0)", "TestStoppedServerShowsInTheLatency", ""},
	{"load runs are checked against the bound", loadFile,
		"\t\tif found {", "\t\tif found && false {", "TestViolationsAreFound", ""},
	{"an interrupted run gives no result", loadFile,
		"if err := ctx.Err(); err != nil {", "if err := ctx.Err(); false {", "TestHalfARunIsNoResult", ""},
	{"a ticket is not done with a missed target", repoFile,
		`status[t.Ticket] == "Done" && !met`, "false && !met", "TestEvidenceIsEnforced", ""},
	{"a ticket is not done with an open requirement", repoFile,
		`if status[r.ticket] == "Done" {`, "if false {", "TestEvidenceIsEnforced", ""},
	{"a clear regression blocks", repoFile,
		"after < before*0.9", "after < before*0.5", "TestRegressionsBlock", ""},
	{"a test without Docker fails", "internal/testenv/testenv.go",
		"must(t, \"Docker is needed for this test\", err)", "if err != nil {\n\t\tt.Skip(err)\n\t}", "TestMissingDockerFails", ""},
	{"one violation in any run counts", repoFile,
		`t.Kind == "max" && t.Value == 0`, "false", "TestEvidenceIsEnforced", ""},
}
