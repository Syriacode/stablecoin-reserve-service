# stablecoin-reserve-service

This repo is stablecoin-reserve-service: Watches stablecoin mint and burn events, reconciles supply against reserves and alerts on drift

Language: go

## How to work with me

- I'm learning, so explain each change and the reasoning behind it.
- Always run the tests after changing code, and show me the output:

```bash
go run .
go test ./...
go vet ./...
gofmt -l .
```

## Learning Go

- I know Python and Solidity well and I'm very new to Go.
- Explain every Go feature when it appears, compared with Python or Solidity, and point to the matching row (G1–G24) in
  section 3 of GUIDE.md.
- When I ask for a hint, give one hint at a time.

## Rules

- Amounts are token units in `*big.Int`, converted from cents only in `recon.CentsToUnits`.
- Never use floats.
- Tests never need a network.
- After changes, run `go test -count=1 ./...`, `go vet ./...` and `gofmt -l .`

## Plan

- GUIDE.md: stablecoin reserve service

## Environment

- My machine runs Windows with Git Bash. Shell commands are POSIX bash.
