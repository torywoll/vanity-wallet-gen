package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mr-tron/base58"
)

// ------------------------------------------------------------------ //
//  数据结构
// ------------------------------------------------------------------ //

type GenerateConfig struct {
	Patterns     string          `json:"patterns"`
	WalletType   string          `json:"wallet_type"`
	MatchType    string          `json:"match_type"`
	Advanced     AdvancedOptions `json:"advanced"`
	MaxResults   int             `json:"max_results"`
	OutputFormat string          `json:"output_format"`
	Threads      int             `json:"threads"`
}

type AdvancedOptions struct {
	CaseSensitive     bool `json:"case_sensitive"`
	SameDigits        bool `json:"same_digits"`
	SequentialDigits  bool `json:"sequential_digits"`
	SameLetters       bool `json:"same_letters"`
	SequentialLetters bool `json:"sequential_letters"`
}

type WalletResult struct {
	Address     string `json:"address"`
	PrivateKey  string `json:"private_key"`
	MatchedRule string `json:"matched_rule"`
}

type JobStatus struct {
	JobID      string
	Running    bool
	Generated  int64
	Found      int64
	PerSecond  int64
	Results    []WalletResult
	Config     GenerateConfig
	StartTime  time.Time
	CancelFunc func()
	mu         sync.RWMutex
}

var (
	jobs   = make(map[string]*JobStatus)
	jobsMu sync.RWMutex
)

// ------------------------------------------------------------------ //
//  入口 & 路由
// ------------------------------------------------------------------ //

func main() {
	gin.SetMode(gin.ReleaseMode)
	r := gin.Default()

	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{"GET", "POST", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type"},
		AllowCredentials: true,
	}))

	r.StaticFile("/", "./index.html")

	api := r.Group("/api/v1")
	{
		api.POST("/generate", handleGenerate)
		api.POST("/stop", handleStop)
		api.GET("/status", handleStatus)
		api.GET("/download", handleDownload)
	}

	fmt.Println("🚀 Server running on http://localhost:8080")
	r.Run(":8080")
}

// ------------------------------------------------------------------ //
//  HTTP Handlers
// ------------------------------------------------------------------ //

func handleGenerate(c *gin.Context) {
	var config GenerateConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if config.MaxResults <= 0 {
		config.MaxResults = 10
	}
	if config.Threads <= 0 || config.Threads > 64 {
		config.Threads = 4
	}

	jobID := uuid.New().String()[:8]
	job := &JobStatus{
		JobID:     jobID,
		Running:   true,
		Config:    config,
		Results:   make([]WalletResult, 0, config.MaxResults),
		StartTime: time.Now(),
	}

	jobsMu.Lock()
	jobs[jobID] = job
	jobsMu.Unlock()

	go runGeneration(job)

	c.JSON(200, gin.H{
		"status":     "started",
		"job_id":     jobID,
		"start_time": job.StartTime,
	})
}

func handleStop(c *gin.Context) {
	var req struct {
		JobID string `json:"job_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}

	jobsMu.RLock()
	job, exists := jobs[req.JobID]
	jobsMu.RUnlock()

	if !exists {
		c.JSON(404, gin.H{"error": "job not found"})
		return
	}

	job.mu.Lock()
	if job.Running {
		job.Running = false
		if job.CancelFunc != nil {
			job.CancelFunc()
		}
	}
	job.mu.Unlock()

	c.JSON(200, gin.H{"status": "stopped"})
}

func handleStatus(c *gin.Context) {
	jobID := c.Query("job_id")

	jobsMu.RLock()
	job, exists := jobs[jobID]
	jobsMu.RUnlock()

	if !exists {
		c.JSON(404, gin.H{"error": "job not found"})
		return
	}

	job.mu.RLock()
	defer job.mu.RUnlock()

	c.JSON(200, gin.H{
		"generated":  job.Generated,
		"found":      job.Found,
		"per_second": job.PerSecond,
		"running":    job.Running,
		"results":    job.Results,
	})
}

func handleDownload(c *gin.Context) {
	jobID := c.Query("job_id")
	format := c.Query("format")

	jobsMu.RLock()
	job, exists := jobs[jobID]
	jobsMu.RUnlock()

	if !exists {
		c.JSON(404, gin.H{"error": "job not found"})
		return
	}

	job.mu.RLock()
	results := make([]WalletResult, len(job.Results))
	copy(results, job.Results)
	job.mu.RUnlock()

	if format == "csv" {
		c.Header("Content-Disposition", "attachment; filename=vanity_wallets.csv")
		c.Header("Content-Type", "text/csv")
		writer := csv.NewWriter(c.Writer)
		_ = writer.Write([]string{"Address", "Private Key", "Matched Rule"})
		for _, r := range results {
			_ = writer.Write([]string{r.Address, r.PrivateKey, r.MatchedRule})
		}
		writer.Flush()
	} else {
		c.Header("Content-Disposition", "attachment; filename=vanity_wallets.json")
		c.JSON(200, results)
	}
}

// ------------------------------------------------------------------ //
//  生成任务调度
// ------------------------------------------------------------------ //

func runGeneration(job *JobStatus) {
	// 用 once 保证 stopChan 只关闭一次
	stopChan := make(chan struct{})
	var stopOnce sync.Once
	cancelFn := func() { stopOnce.Do(func() { close(stopChan) }) }

	job.mu.Lock()
	job.CancelFunc = cancelFn
	job.mu.Unlock()

	// 性能统计 goroutine
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		lastCount := int64(0)
		lastTime := time.Now()
		for {
			select {
			case <-stopChan:
				return
			case <-ticker.C:
				now := time.Now()
				cur := atomic.LoadInt64(&job.Generated)
				elapsed := now.Sub(lastTime).Seconds()
				if elapsed > 0 {
					atomic.StoreInt64(&job.PerSecond, int64(float64(cur-lastCount)/elapsed))
				}
				lastCount = cur
				lastTime = now
				if atomic.LoadInt64(&job.Found) >= int64(job.Config.MaxResults) {
					cancelFn()
					return
				}
			}
		}
	}()

	// 结果收集 channel（带缓冲，减少 worker 阻塞）
	resultChan := make(chan WalletResult, job.Config.Threads*8)

	var wg sync.WaitGroup
	for i := 0; i < job.Config.Threads; i++ {
		wg.Add(1)
		go worker(job, resultChan, stopChan, &wg)
	}

	// 等待所有 worker 结束后关闭结果 channel
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// 主 goroutine 消费结果（串行写，无锁竞争）
	for result := range resultChan {
		job.mu.Lock()
		job.Results = append(job.Results, result)
		job.mu.Unlock()

		found := atomic.AddInt64(&job.Found, 1)
		if found >= int64(job.Config.MaxResults) {
			cancelFn()
		}
	}

	job.mu.Lock()
	job.Running = false
	job.mu.Unlock()
}

// ------------------------------------------------------------------ //
//  Worker：批量生成，减少 channel 开销
// ------------------------------------------------------------------ //

const batchSize = 32

func worker(job *JobStatus, resultChan chan<- WalletResult, stopChan <-chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()
	cfg := job.Config

	for {
		select {
		case <-stopChan:
			return
		default:
		}

		if atomic.LoadInt64(&job.Found) >= int64(cfg.MaxResults) {
			return
		}

		// 批量生成，摊薄 channel/select 开销
		for i := 0; i < batchSize; i++ {
			wallet := generateWallet(cfg.WalletType)
			atomic.AddInt64(&job.Generated, 1)

			matched, rule := checkMatchWithRule(wallet.Address, cfg)
			if matched {
				wallet.MatchedRule = rule
				select {
				case resultChan <- wallet:
				case <-stopChan:
					return
				}
			}
		}
	}
}

// ------------------------------------------------------------------ //
//  钱包生成
// ------------------------------------------------------------------ //

func generateWallet(walletType string) WalletResult {
	switch walletType {
	case "BTC":
		return generateBTCWallet()
	case "ETH":
		return generateETHWallet()
	case "TRON":
		return generateTRONWallet()
	default:
		return generateETHWallet()
	}
}

func generateBTCWallet() WalletResult {
	privKey, _ := btcec.NewPrivateKey()
	wif, _ := btcutil.NewWIF(privKey, &chaincfg.MainNetParams, true)
	pubKey := privKey.PubKey()
	address, _ := btcutil.NewAddressPubKey(pubKey.SerializeCompressed(), &chaincfg.MainNetParams)
	return WalletResult{
		Address:    address.EncodeAddress(),
		PrivateKey: wif.String(),
	}
}

func generateETHWallet() WalletResult {
	privKey, _ := ecdsa.GenerateKey(crypto.S256(), rand.Reader)
	privKeyBytes := crypto.FromECDSA(privKey)
	address := crypto.PubkeyToAddress(privKey.PublicKey)
	return WalletResult{
		Address:    address.Hex(),
		PrivateKey: hex.EncodeToString(privKeyBytes),
	}
}

func generateTRONWallet() WalletResult {
	privKey, _ := ecdsa.GenerateKey(crypto.S256(), rand.Reader)
	privKeyBytes := crypto.FromECDSA(privKey)

	pubKey := crypto.FromECDSAPub(&privKey.PublicKey)
	hash := crypto.Keccak256(pubKey[1:])
	addr := hash[12:]

	addrWithPrefix := append([]byte{0x41}, addr...)
	h1 := sha256.Sum256(addrWithPrefix)
	h2 := sha256.Sum256(h1[:])
	addrWithChecksum := append(addrWithPrefix, h2[:4]...)
	address := base58.Encode(addrWithChecksum)

	return WalletResult{
		Address:    address,
		PrivateKey: hex.EncodeToString(privKeyBytes),
	}
}

// ------------------------------------------------------------------ //
//  核心：统一匹配入口，同时返回规则描述（避免二次检查）
// ------------------------------------------------------------------ //

// checkMatchWithRule 返回 (是否匹配, 规则描述)
func checkMatchWithRule(address string, config GenerateConfig) (bool, string) {
	rules := make([]string, 0, 4)

	// --- 1. Pattern 匹配 ---
	patterns := parsePatterns(config.Patterns)
	for _, pattern := range patterns {
		matchType, ok := patternMatch(address, pattern, config)
		if ok {
			rules = append(rules, fmt.Sprintf("Pattern:%s(%s)", pattern, matchType))
		}
	}

	// --- 2. Advanced 匹配（位置约束） ---
	advRules := advancedMatch(address, config)
	rules = append(rules, advRules...)

	if len(rules) == 0 {
		return false, ""
	}
	return true, strings.Join(rules, ", ")
}

// patternMatch 检查单个 pattern，返回 (matchType, matched)
func patternMatch(address, pattern string, config GenerateConfig) (string, bool) {
	checkAddr := address
	checkPattern := pattern
	if !config.Advanced.CaseSensitive {
		checkAddr = strings.ToLower(checkAddr)
		checkPattern = strings.ToLower(checkPattern)
	}

	// 去掉链前缀后用于 Prefix 检查
	strippedAddr := stripChainPrefix(checkAddr, config.WalletType)

	switch config.MatchType {
	case "Prefix":
		if strings.HasPrefix(strippedAddr, checkPattern) {
			return "Prefix", true
		}
	case "Suffix":
		if strings.HasSuffix(checkAddr, checkPattern) {
			return "Suffix", true
		}
	case "Contains":
		if strings.Contains(checkAddr, checkPattern) {
			return "Contains", true
		}
	}
	return "", false
}

// ------------------------------------------------------------------ //
//  Advanced 规则
//
//  规则说明：
//    Prefix  → 去掉链前缀（T / 0x / 1 / 3）后，从第 0 位开始连续 4 字符
//    Suffix  → 末尾 4 字符
//    Contains→ 地址任意位置（兼容旧逻辑）
//
//  例：TRON Prefix  T[AAAA]xxxxx  ✓
//      ETH  Prefix  0x[1111]xxxx  ✓
//      BTC  Prefix  1[abcd]xxxxx  ✓
// ------------------------------------------------------------------ //

func advancedMatch(address string, config GenerateConfig) []string {
	adv := config.Advanced
	if !adv.SameDigits && !adv.SequentialDigits && !adv.SameLetters && !adv.SequentialLetters {
		return nil
	}

	checkAddr := address
	if !adv.CaseSensitive {
		checkAddr = strings.ToLower(checkAddr)
	}

	var target string
	switch config.MatchType {
	case "Prefix":
		stripped := stripChainPrefix(checkAddr, config.WalletType)
		if len(stripped) < 4 {
			return nil
		}
		target = stripped[:4]
	case "Suffix":
		if len(checkAddr) < 4 {
			return nil
		}
		target = checkAddr[len(checkAddr)-4:]
	case "Contains":
		// 任意位置：扫描整串
		return advancedContainsRules(checkAddr, adv)
	default:
		return nil
	}

	// 只检查固定 4 字符窗口
	return applyAdvancedRules(target, adv)
}

// applyAdvancedRules 对一个 4 字符窗口应用 advanced 规则
func applyAdvancedRules(s string, adv AdvancedOptions) []string {
	if len(s) < 4 {
		return nil
	}
	var rules []string
	if adv.SameDigits && isSameDigits(s) {
		rules = append(rules, "SameDigits(4)")
	}
	if adv.SequentialDigits && isSequentialDigits(s) {
		rules = append(rules, "SeqDigits(4)")
	}
	if adv.SameLetters && isSameLetters(s) {
		rules = append(rules, "SameLetters(4)")
	}
	if adv.SequentialLetters && isSequentialLetters(s) {
		rules = append(rules, "SeqLetters(4)")
	}
	return rules
}

// advancedContainsRules 扫描任意位置（Contains 模式）
func advancedContainsRules(address string, adv AdvancedOptions) []string {
	var rules []string
	if adv.SameDigits && hasSameDigits(address) {
		rules = append(rules, "SameDigits(4+)")
	}
	if adv.SequentialDigits && hasSequentialDigits(address) {
		rules = append(rules, "SeqDigits(4+)")
	}
	if adv.SameLetters && hasSameLetters(address) {
		rules = append(rules, "SameLetters(4+)")
	}
	if adv.SequentialLetters && hasSequentialLetters(address) {
		rules = append(rules, "SeqLetters(4+)")
	}
	return rules
}

// ------------------------------------------------------------------ //
//  链前缀剥离
//
//  TRON  : T…      → 去掉首字节 'T'  (长度 34)
//  ETH   : 0x…     → 去掉 '0x'
//  BTC   : 1… / 3… → 去掉首字节
// ------------------------------------------------------------------ //

func stripChainPrefix(address, walletType string) string {
	switch walletType {
	case "TRON":
		if len(address) > 0 && (address[0] == 'T' || address[0] == 't') {
			return address[1:]
		}
	case "ETH":
		if strings.HasPrefix(address, "0x") || strings.HasPrefix(address, "0X") {
			return address[2:]
		}
	case "BTC":
		// P2PKH 以 '1' 开头，P2SH 以 '3' 开头
		if len(address) > 0 && (address[0] == '1' || address[0] == '3') {
			return address[1:]
		}
	}
	return address
}

// ------------------------------------------------------------------ //
//  基础断言函数（只看前4字符）
// ------------------------------------------------------------------ //

func isSameDigits(s string) bool {
	if len(s) < 4 {
		return false
	}
	c := s[0]
	if c < '0' || c > '9' {
		return false
	}
	return s[1] == c && s[2] == c && s[3] == c
}

func isSequentialDigits(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s[1] == s[0]+1 && s[2] == s[0]+2 && s[3] == s[0]+3
}

func isSameLetters(s string) bool {
	if len(s) < 4 {
		return false
	}
	c := s[0]
	if !isLetter(c) {
		return false
	}
	return s[1] == c && s[2] == c && s[3] == c
}

func isSequentialLetters(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if !isLetter(s[i]) {
			return false
		}
	}
	return s[1] == s[0]+1 && s[2] == s[0]+2 && s[3] == s[0]+3
}

func isLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// ------------------------------------------------------------------ //
//  Contains 模式：扫描整串的辅助函数
// ------------------------------------------------------------------ //

func hasSameDigits(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		c := str[i]
		if c >= '0' && c <= '9' && str[i+1] == c && str[i+2] == c && str[i+3] == c {
			return true
		}
	}
	return false
}

func hasSequentialDigits(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		c := str[i]
		if c >= '0' && c <= '9' && str[i+1] == c+1 && str[i+2] == c+2 && str[i+3] == c+3 {
			return true
		}
	}
	return false
}

func hasSameLetters(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		c := str[i]
		if isLetter(c) && str[i+1] == c && str[i+2] == c && str[i+3] == c {
			return true
		}
	}
	return false
}

func hasSequentialLetters(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		c := str[i]
		if isLetter(c) && str[i+1] == c+1 && str[i+2] == c+2 && str[i+3] == c+3 {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------------ //
//  工具
// ------------------------------------------------------------------ //

func parsePatterns(patterns string) []string {
	if patterns == "" {
		return nil
	}
	parts := strings.Split(patterns, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			result = append(result, t)
		}
	}
	return result
}