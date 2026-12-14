---
name: code-review
description: Structured code review for Go changes, checking correctness, error handling and tests
when_to_use: when the user asks for a review, or before declaring a refactor finished
---

# Code review skill

When this skill is active, review changes in this exact order and report only
the issues you can substantiate.

## 1. Correctness

- Does the code do what the request asked, including edge cases?
- Are error paths handled, or silently swallowed?
- Are maps/slices copied before being handed to another goroutine?

## 2. Concurrency

- Any shared state without a mutex or channel handoff?
- Is every `go func` guaranteed to return, or does it leak?
- Are contexts propagated to blocking calls?

## 3. Resource handling

- Is every file, response body and stream closed?
- Are child processes reaped, including on timeout?

## 4. Tests

- Is the new behaviour covered by a test that would fail without the change?
- Do the tests assert behaviour rather than implementation details?

## Output format

```
path/to/file.go:42  [severity] problem
  why it matters
  suggested fix
```

Severity is one of `blocker`, `major`, `minor`, `nit`. If you find nothing,
say so explicitly instead of inventing issues.
