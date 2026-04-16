package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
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
	CSVFile    *os.File
	CSVWriter  *csv.Writer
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
	if _, err := os.Stat("config.json"); err == nil {
		fmt.Println("📝 Found config.json, starting auto generation...")
		runAutoMode()
		return
	}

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
//  Auto 模式
// ------------------------------------------------------------------ //

func runAutoMode() {
	data, err := os.ReadFile("config.json")
	if err != nil {
		fmt.Println("❌ Error reading config.json:", err)
		return
	}

	var config GenerateConfig
	if err := json.Unmarshal(data, &config); err != nil {
		fmt.Println("❌ Error parsing config.json:", err)
		return
	}

	if config.MaxResults <= 0 {
		config.MaxResults = 10
	}
	if config.Threads <= 0 || config.Threads > 128 {
		config.Threads = 4
	}

	job := &JobStatus{
		JobID:     "auto",
		Running:   true,
		Config:    config,
		Results:   make([]WalletResult, 0, config.MaxResults),
		StartTime: time.Now(),
	}

	filename := fmt.Sprintf("%s-%s.csv", config.WalletType, time.Now().Format("2006-01-02"))
	if err := openCSV(job, filename); err != nil {
		fmt.Println("❌ Error creating CSV file:", err)
		return
	}
	defer job.CSVWriter.Flush()
	defer job.CSVFile.Close()

	fmt.Printf("🎯 Auto mode started. Output: %s\n", filename)
	fmt.Printf("⚙️  Config: Type=%s, Match=%s, Threads=%d, MaxResults=%d\n",
		config.WalletType, config.MatchType, config.Threads, config.MaxResults)
	fmt.Println(runtime.GOMAXPROCS(0))

	runGeneration(job)

	fmt.Printf("\n✅ Generation completed!\n")
	fmt.Printf("📊 Generated: %d, Found: %d\n", job.Generated, job.Found)
	fmt.Printf("💾 Results saved to: %s\n", filename)
}

// openCSV 创建或追加 CSV 文件并写入表头（若文件为空）
func openCSV(job *JobStatus, filename string) error {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	job.CSVFile = file
	job.CSVWriter = csv.NewWriter(file)

	stat, _ := file.Stat()
	if stat.Size() == 0 {
		_ = job.CSVWriter.Write([]string{"Address", "Private Key", "Matched Rule"})
		job.CSVWriter.Flush()
	}
	return nil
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
	if config.Threads <= 0 || config.Threads > 128 {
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

	filename := fmt.Sprintf("csv-%s.csv", time.Now().Format("2006-01-02"))
	if err := openCSV(job, filename); err != nil {
		c.JSON(500, gin.H{"error": "Failed to create CSV file"})
		return
	}

	jobsMu.Lock()
	jobs[jobID] = job
	jobsMu.Unlock()

	go runGeneration(job)

	c.JSON(200, gin.H{
		"status":     "started",
		"job_id":     jobID,
		"start_time": job.StartTime,
		"output":     filename,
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

				if job.JobID == "auto" {
					fmt.Printf("\r⚡ Speed: %d/s | Generated: %d | Found: %d/%d",
						atomic.LoadInt64(&job.PerSecond),
						atomic.LoadInt64(&job.Generated),
						atomic.LoadInt64(&job.Found),
						job.Config.MaxResults)
				}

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

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// 主 goroutine 串行消费结果
	for result := range resultChan {
		job.mu.Lock()
		job.Results = append(job.Results, result)
		if job.CSVWriter != nil {
			_ = job.CSVWriter.Write([]string{result.Address, result.PrivateKey, result.MatchedRule})
			job.CSVWriter.Flush()
		}
		job.mu.Unlock()

		found := atomic.AddInt64(&job.Found, 1)
		if found >= int64(job.Config.MaxResults) {
			cancelFn()
		}
	}

	job.mu.Lock()
	job.Running = false
	if job.CSVWriter != nil {
		job.CSVWriter.Flush()
	}
	if job.CSVFile != nil {
		job.CSVFile.Close()
	}
	job.mu.Unlock()
}

// ------------------------------------------------------------------ //
//  Worker：批量生成，减少 channel/select 开销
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
//  核心匹配：一次扫描同时返回是否匹配和规则描述
// ------------------------------------------------------------------ //

func checkMatchWithRule(address string, config GenerateConfig) (bool, string) {
	rules := make([]string, 0, 4)

	// 1. Pattern 匹配
	for _, pattern := range parsePatterns(config.Patterns) {
		if mt, ok := patternMatch(address, pattern, config); ok {
			rules = append(rules, fmt.Sprintf("Pattern:%s(%s)", pattern, mt))
		}
	}

	// 2. Advanced 匹配（位置约束）
	rules = append(rules, advancedMatch(address, config)...)

	if len(rules) == 0 {
		return false, ""
	}
	return true, strings.Join(rules, ", ")
}

func patternMatch(address, pattern string, config GenerateConfig) (string, bool) {
	checkAddr := address
	checkPattern := pattern
	if !config.Advanced.CaseSensitive {
		checkAddr = strings.ToLower(checkAddr)
		checkPattern = strings.ToLower(checkPattern)
	}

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
//  Prefix  → 去掉链前缀后从第 0 位起 4 字符
//  Suffix  → 末尾 4 字符
//  Contains→ 任意位置（兼容旧逻辑）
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

	switch config.MatchType {
	case "Prefix":
		stripped := stripChainPrefix(checkAddr, config.WalletType)
		if len(stripped) < 4 {
			return nil
		}
		return applyAdvancedRules(stripped[:4], adv)
	case "Suffix":
		if len(checkAddr) < 4 {
			return nil
		}
		return applyAdvancedRules(checkAddr[len(checkAddr)-4:], adv)
	case "Contains":
		return advancedContainsRules(checkAddr, adv)
	}
	return nil
}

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
		if len(address) > 0 && (address[0] == '1' || address[0] == '3') {
			return address[1:]
		}
	}
	return address
}

// ------------------------------------------------------------------ //
//  基础断言（固定 4 字符窗口）
// ------------------------------------------------------------------ //

func isSameDigits(s string) bool {
	c := s[0]
	return c >= '0' && c <= '9' && s[1] == c && s[2] == c && s[3] == c
}

func isSequentialDigits(s string) bool {
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s[1] == s[0]+1 && s[2] == s[0]+2 && s[3] == s[0]+3
}

func isSameLetters(s string) bool {
	c := s[0]
	return isLetter(c) && s[1] == c && s[2] == c && s[3] == c
}

func isSequentialLetters(s string) bool {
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
//  Contains 模式：扫描整串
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