---
name: ffkube-quality-review
description: Measure and judge the code quality of the ffkube project and explain the result in plain words to readers who know Kubernetes but not Go. Use it when they ask whether the code is good, clean, well tested, maintainable, safe to deploy or "how a Go expert would see it", for a health check before a release or after a large change, or to explain a linter, coverage, vulnerability or race detector result of this project. It produces a report with measurements, findings and effort. Not for finding bugs in a diff (use a code review for that) and not for making the changes (ffkube-go, -kubernetes and -testing).
---

# Quality review for readers who do not know Go

The reader decides what gets fixed but may not be able to check a claim about Go. So
every statement needs a measurement, a file and line, or an example of what
would go wrong. "Not idiomatic" is not a reason; "a renamed option breaks every
conversion and no test notices" is one.

This is a review, so change nothing in the project unless asked.

## 1. Measure

From the project root:

```sh
<this skill's folder>/scripts/measure.sh           # 2 to 5 minutes
<this skill's folder>/scripts/measure.sh --race    # 2 to 10 minutes more
```

It covers size, formatting, `go vet`, dependencies, known vulnerabilities,
linter, complexity, tests and coverage. It writes only to `$TMPDIR` and
`~/.cache/ffkube-tools`. If `/tmp` is small, point `TMPDIR` and
`GOTMPDIR` to a new folder below `~/.cache`, and delete it afterwards. Check for
the line `WARNING: the cluster tests are skipped`; without them the
result for the operator is worthless.

If a test fails, run it alone before reporting it. Under load, tests can time out.

## 2. Judge

Read the code around each finding. Tools point at places; they do not know
whether something matters. Then go through what no tool sees:

- Does each package still do one job, and do dependencies point the right way?
  (table in `ffkube-go`)
- Does every skipped or failed file leave a message that the user sees?
- Does each status have one writer? Do names, comments and `README.md` still
  match the code?
- Could a wrong value in YAML have been rejected by `kubectl apply`?
- Which agreements between two places could break without a test noticing?
  Prove it: change one side **in a copy** of the project and run the tests.
- Is anything there that nobody uses, or more general than needed?

Then sort:

| Level | Meaning |
|---|---|
| **Fix soon** | can lose data, stop the queue, or hide a failure, and nothing would notice |
| **Worth fixing** | makes the next change riskier or a problem harder to find |
| **When convenient** | small, or only cheap while it is still early |
| **Taste** | experts disagree; the present way is fine |

Be strict: most projects of this size have few items on the first level, often
none. Do not promote a finding to make the report look thorough. Read
`references/baseline.md` first; it lists what was already looked at and accepted,
so that it is not reported again.

## 3. How to read the numbers

| Measurement | Good | What it does not say |
|---|---|---|
| gofmt, vet, tidy | no output | nothing about design |
| Tests | all pass, none skipped | whether they check the right things |
| Coverage | no fixed target; `plan` above 95%, `controller` and `convert` about 90% | 0% surely means untested; 100% does not mean correct |
| Race detector | 0 reports | only covers code that the tests ran |
| govulncheck | "No vulnerabilities found" | how serious a hole is *here*; read whether outsiders can reach it |
| Linter | 0 findings, or each one explained | see above |
| Complexity over 20 | a reason to look | long lists of simple checks also score high |
| Direct dependencies | 8; growth needs a reason | |

For a vulnerability, say what an attacker would have to do. The operator's ports
are reachable only inside the cluster. ffmpeg reads files from the
internet, and govulncheck does not look at ffmpeg; its version is set in
the `Dockerfile` and must be raised there.

## 4. Report

Short sentences, plain words, no praise without a fact. Explain each term once,
at its first use; compare with things from operations where that helps ("a
linter is like `shellcheck`"). Use this structure:

```markdown
# Code quality of ffkube, DATE, commit HASH

**Verdict:** two or three sentences. Can it be used? What is the main weakness?

## Measured
| What | Result | Good would be | Verdict |

## What to fix
### 1. TITLE THAT SAYS WHAT CAN HAPPEN (level, effort)
**Where:** file:line
**What:** the present state, understandable without reading the code
**Why it matters:** a concrete situation in the user's cluster
**Fix:** one or two sentences. **Done when:** a command or an observation

## What is good
three to six points with file:line, also as a pattern to keep

## Taste, no action needed

## Not checked
```

- Most important first. At most ten findings; summarise the rest in one line.
- Effort is a guess at the work in this code: small (one place), medium
  (several files plus a test), large (a design decision).
- "Done when" lets the maintainer verify a fix without reading Go.
- Say what was not measured and why. If something was only read and not tried,
  say so.

`references/terms.md` has short explanations of Go and testing terms for this
reader. Use them instead of inventing new ones each time.
