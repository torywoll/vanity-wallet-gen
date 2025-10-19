
# vanity-wallet-gen

> Cryptocurrency Vanity Address Generator — generate “nice” wallet addresses (vanity addresses) for BTC, ETH, TRON using custom matching rules (prefix / suffix / contains / advanced patterns).

---

## Project Summary
`vanity-wallet-gen` is a full-stack (front-end + Go back-end) system to bulk-generate cryptocurrency vanity wallet addresses. You can specify patterns (comma-separated) and advanced rules (case sensitivity, repeated/sequential digits/letters). Supports BTC, ETH and TRON.

> ⚠️ **Important:** After installing dependencies, **run the generator in an *offline* environment** for security.

---

## Table of Contents
- [Quick Start](#quick-start)
- [Project Structure](#project-structure)
- [Configuration (config.json example)](#configuration-configjson-example)
- [API](#api)
- [Matching Rules & Advanced Options](#matching-rules--advanced-options)
- [Performance & Tuning](#performance--tuning)
- [Security](#security)
- [FAQ / Troubleshooting](#faq--troubleshooting)
- [Benchmarks](#benchmarks)
- [Tech Stack](#tech-stack)
- [License & Contributing](#license--contributing)
- [Donations](#donations)

---

## Quick Start

### Prerequisites
- Go 1.21+

Check Go:
```bash
go version
# expect: go version go1.21.x ...
```

### Initialize project
```bash
mkdir vanity-wallet-gen
cd vanity-wallet-gen
# copy main.go main_s.go go.mod index.html README.md into this folder
go mod download
go mod tidy
```

### Run (dev)
```bash
go run main.go
# or run the headless CLI version
go run main_s.go
```

Open: http://localhost:8080

### Build binary
```bash
# Linux/Mac
go build -o vanity-wallet-gen main.go

# Windows
go build -o vanity-wallet-gen.exe main.go
```

Run:
```bash
./vanity-wallet-gen
```

---

## Project Structure
```
vanity-wallet-gen/
├── main.go           # Go backend (with web UI)
├── main_s.go         # Go headless CLI version (reads config.json)
├── go.mod
├── index.html        # Frontend UI
└── README.md         # This document
```

---

## Configuration (config.json example)
Create `config.json` next to `main_s.go` for headless runs:

```json
{
  "patterns": "Tory,LOVE,8888",
  "wallet_type": "TRON",
  "match_type": "Suffix",
  "advanced": {
      "case_sensitive": true,
      "same_digits": true,
      "sequential_digits": false,
      "same_letters": true,
      "sequential_letters": false
  },
  "max_results": 10,
  "output_format": "csv",
  "threads": 4
}
```

Start headless:
```bash
go run main_s.go
```

---

## API (Base URL: http://localhost:8080/api/v1)

### POST /generate
Start a generate job.

Request body:
```json
{
  "patterns": "abc,123",
  "wallet_type": "TRON",
  "match_type": "Prefix",
  "advanced": {
    "case_sensitive": true,
    "same_digits": false,
    "sequential_digits": true,
    "same_letters": false,
    "sequential_letters": false
  },
  "max_results": 10,
  "output_format": "json",
  "threads": 4
}
```

Response:
```json
{
  "status": "started",
  "job_id": "a3f1c0c8",
  "start_time": "2025-10-18T10:30:00Z"
}
```

### POST /stop
Stop a running job.

Request:
```json
{ "job_id": "a3f1c0c8" }
```

Response:
```json
{ "status": "stopped" }
```

### GET /status?job_id=<id>
Get progress and results.

Response:
```json
{
  "generated": 15000,
  "found": 3,
  "per_second": 2500,
  "running": true,
  "results": [
    {
      "address": "TAbcxyz123...",
      "private_key": "0a1b2c3d...",
      "matched_rule": "Pattern: abc (Prefix)"
    }
  ]
}
```

### GET /download?job_id=<id>&format=json|csv
Download results as JSON or CSV.

---

## Matching Rules & Advanced Options

**Pattern Match Types**
- Prefix — match at the start of the address (for TRON, matching typically begins after the leading `T`)
- Suffix — match at the end
- Contains — match anywhere in the address

**Advanced Options**
- case_sensitive: boolean
- same_digits (4+): match addresses with ≥4 identical consecutive digits (e.g., 1111, 8888)
- sequential_digits (4+): match ≥4 increasing/decreasing sequential digits (e.g., 1234, 8765)
- same_letters (4+): match ≥4 identical consecutive letters (e.g., aaaa)
- sequential_letters (4+): match ≥4 sequential letters (e.g., abcd, WXYZ)

**Logic**
- Without any patterns: at least one Advanced Option must be enabled.
- With patterns: (Pattern && MatchType) || AdvancedOptions

---

## Performance & Tuning

**Threads recommendation**
- Single-core: 2–4 threads
- Multi-core: 4–8 threads
- High-performance servers: 8–16 threads

**Difficulty**
- 1–2 chars: seconds
- 3–4 chars: minutes
- 5+ chars: hours to days

**Resource usage**
- CPU: high
- Memory: low (<100MB typical)
- Network: low (API only)

---

## Security

- Always run generation offline for any addresses that will hold real funds.
- Keep private keys secure and encrypted.
- Do not upload generated private keys to third-party servers.
- Use testnets for experiments.

---

## FAQ / Troubleshooting

**Dependencies fail to download**
```bash
go env -w GOPROXY=https://goproxy.cn,direct
go mod download
```

**CORS issues**
- Access the UI via http://localhost:8080
- Backend includes CORS headers

**Slow generation**
- Increase threads
- Reduce pattern length

**Port conflict**
Modify in main.go:
```go
r.Run(":8080")  // change port if needed
```

---

## Benchmarks

Macbook Air M2
| Wallet | Threads | Speed (/sec) |
|--------|----------|--------------|
| BTC | 8 | ~80,500 |
| ETH | 8 | ~100,000 |
| TRON | 8 | ~100,500 |

Mac Mini M4
| Wallet | Threads | Speed (/sec) |
|--------|----------|--------------|
| BTC | 10 | ~190,000 |
| ETH | 10 | ~200,000 |
| TRON | 10 | ~190,000 |

---

## Tech Stack
**Backend:**
- Go 1.21+
- Gin Web Framework
- btcsuite/btcd (BTC)
- go-ethereum (ETH)
- base58 (TRON)

**Frontend:**
- HTML5 + Tailwind CSS
- Vanilla JavaScript
- Fetch API

---

## License & Contributing
Licensed under **GNU GPL v3.0**.  
Contributions welcome — open Issues or PRs.

---

## Donations
If you find this tool useful, donations are appreciated (TRON TRX):

**TRON (TRX) address:** `TK77hxeLPTCDd1fVGbVSJdbuQPD4DrTory`

---

## Disclaimer
This tool is for **research and educational** use only. The author is not responsible for misuse or financial loss.
