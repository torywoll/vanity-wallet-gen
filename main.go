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

// 配置结构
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

// 钱包结果
type WalletResult struct {
	Address     string `json:"address"`
	PrivateKey  string `json:"private_key"`
	MatchedRule string `json:"matched_rule"`
}

// 任务状态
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

func main() {
	gin.SetMode(gin.ReleaseMode)
	r := gin.Default()

	// CORS配置
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{"GET", "POST", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type"},
		AllowCredentials: true,
	}))

	// 静态文件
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

// 启动生成任务
func handleGenerate(c *gin.Context) {
	var config GenerateConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}

	// 参数验证
	if config.MaxResults <= 0 {
		config.MaxResults = 10
	}
	if config.Threads <= 0 || config.Threads > 32 {
		config.Threads = 4
	}

	jobID := uuid.New().String()[:8]

	job := &JobStatus{
		JobID:     jobID,
		Running:   true,
		Config:    config,
		Results:   make([]WalletResult, 0),
		StartTime: time.Now(),
	}

	jobsMu.Lock()
	jobs[jobID] = job
	jobsMu.Unlock()

	// 启动生成任务
	go runGeneration(job)

	c.JSON(200, gin.H{
		"status":     "started",
		"job_id":     jobID,
		"start_time": job.StartTime,
	})
}

// 停止任务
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
	job.Running = false
	if job.CancelFunc != nil {
		job.CancelFunc()
	}
	job.mu.Unlock()

	c.JSON(200, gin.H{"status": "stopped"})
}

// 获取状态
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

// 下载结果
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
	results := job.Results
	job.mu.RUnlock()

	if format == "csv" {
		c.Header("Content-Disposition", "attachment; filename=vanity_wallets.csv")
		c.Header("Content-Type", "text/csv")

		writer := csv.NewWriter(c.Writer)
		writer.Write([]string{"Address", "Private Key", "Matched Rule"})
		for _, r := range results {
			writer.Write([]string{r.Address, r.PrivateKey, r.MatchedRule})
		}
		writer.Flush()
	} else {
		c.Header("Content-Disposition", "attachment; filename=vanity_wallets.json")
		c.JSON(200, results)
	}
}

// 运行生成任务
func runGeneration(job *JobStatus) {
	var wg sync.WaitGroup
	resultChan := make(chan WalletResult, 100)
	stopChan := make(chan struct{})

	job.CancelFunc = func() {
		close(stopChan)
	}

	// 统计goroutine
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
				current := atomic.LoadInt64(&job.Generated)
				elapsed := now.Sub(lastTime).Seconds()
				if elapsed > 0 {
					perSec := int64(float64(current-lastCount) / elapsed)
					atomic.StoreInt64(&job.PerSecond, perSec)
				}
				lastCount = current
				lastTime = now

				if atomic.LoadInt64(&job.Found) >= int64(job.Config.MaxResults) {
					job.mu.Lock()
					job.Running = false
					job.mu.Unlock()
					close(stopChan)
					return
				}
			}
		}
	}()

	// 结果收集
	go func() {
		for result := range resultChan {
			job.mu.Lock()
			job.Results = append(job.Results, result)
			job.mu.Unlock()
			atomic.AddInt64(&job.Found, 1)

			if atomic.LoadInt64(&job.Found) >= int64(job.Config.MaxResults) {
				close(stopChan)
				return
			}
		}
	}()

	// 启动工作线程
	for i := 0; i < job.Config.Threads; i++ {
		wg.Add(1)
		go worker(job, resultChan, stopChan, &wg)
	}

	wg.Wait()
	close(resultChan)

	job.mu.Lock()
	job.Running = false
	job.mu.Unlock()
}

// 工作线程
func worker(job *JobStatus, resultChan chan<- WalletResult, stopChan <-chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()

	for {
		select {
		case <-stopChan:
			return
		default:
			if atomic.LoadInt64(&job.Found) >= int64(job.Config.MaxResults) {
				return
			}

			wallet := generateWallet(job.Config.WalletType)
			atomic.AddInt64(&job.Generated, 1)

			if checkMatch(wallet.Address, job.Config) {
				wallet.MatchedRule = getMatchedRule(wallet.Address, job.Config)
				resultChan <- wallet
			}
		}
	}
}

// 生成钱包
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

// 生成BTC钱包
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

// 生成ETH钱包
func generateETHWallet() WalletResult {
	privKey, _ := ecdsa.GenerateKey(crypto.S256(), rand.Reader)
	privKeyBytes := crypto.FromECDSA(privKey)
	address := crypto.PubkeyToAddress(privKey.PublicKey)

	return WalletResult{
		Address:    address.Hex(),
		PrivateKey: hex.EncodeToString(privKeyBytes),
	}
}

// 生成TRON钱包
func generateTRONWallet() WalletResult {
	privKey, _ := ecdsa.GenerateKey(crypto.S256(), rand.Reader)
	privKeyBytes := crypto.FromECDSA(privKey)

	// 1. 获取公钥（去掉第一个字节0x04）
	pubKey := crypto.FromECDSAPub(&privKey.PublicKey)

	// 2. Keccak256哈希，取后20字节
	hash := crypto.Keccak256(pubKey[1:])
	addr := hash[12:]

	// 3. 添加0x41前缀（TRON主网地址前缀）
	addrWithPrefix := append([]byte{0x41}, addr...)

	// 4. 使用 SHA256 双重哈希计算 checksum（不是 Keccak256！）
	h1 := sha256.Sum256(addrWithPrefix)
	h2 := sha256.Sum256(h1[:])
	checksum := h2[:4]

	// 5. 拼接地址和checksum，然后Base58编码
	addrWithChecksum := append(addrWithPrefix, checksum...)
	address := base58.Encode(addrWithChecksum)

	return WalletResult{
		Address:    address,
		PrivateKey: hex.EncodeToString(privKeyBytes),
	}
}

// 检查是否匹配
func checkMatch(address string, config GenerateConfig) bool {
	patterns := parsePatterns(config.Patterns)

	// 检查 Pattern 匹配
	patternMatch := false
	if len(patterns) > 0 {
		patternMatch = checkPatternMatch(address, patterns, config)
	}

	// 检查 Advanced 匹配（带位置约束）
	advancedMatch := checkAdvancedWithPosition(address, config)

	if len(patterns) > 0 {
		return patternMatch || advancedMatch
	}
	return advancedMatch
}
func checkPatternMatch(address string, patterns []string, config GenerateConfig) bool {
	for _, pattern := range patterns {
		checkAddr := address
		checkPattern := pattern

		if !config.Advanced.CaseSensitive {
			checkAddr = strings.ToLower(checkAddr)
			checkPattern = strings.ToLower(checkPattern)
		}

		testAddr := checkAddr
		if config.WalletType == "TRON" && config.MatchType == "Prefix" && len(testAddr) > 0 {
			testAddr = testAddr[1:] // 跳过 T
		}

		switch config.MatchType {
		case "Prefix":
			if strings.HasPrefix(testAddr, checkPattern) {
				return true
			}
		case "Suffix":
			if strings.HasSuffix(checkAddr, checkPattern) {
				return true
			}
		case "Contains":
			if strings.Contains(checkAddr, checkPattern) {
				return true
			}
		}
	}
	return false
}
func checkAdvancedWithPosition(address string, config GenerateConfig) bool {
	adv := config.Advanced
	if !adv.SameDigits && !adv.SequentialDigits && !adv.SameLetters && !adv.SequentialLetters {
		return false
	}

	checkAddr := address
	if !adv.CaseSensitive {
		checkAddr = strings.ToLower(checkAddr)
	}

	switch config.MatchType {
	case "Prefix":
		return checkAdvancedAtPrefix(checkAddr, adv, config.WalletType)
	case "Suffix":
		return checkAdvancedAtSuffix(checkAddr, adv)
	case "Contains":
		return checkAdvanced(address, config) // 原有逻辑，任意位置
	}

	return false
}
func checkAdvancedAtPrefix(address string, adv AdvancedOptions, walletType string) bool {
	// TRON 跳过开头的 T
	start := 0
	if walletType == "TRON" && len(address) > 0 {
		start = 1
	}

	// 只检查前4个字符
	if len(address) < start+4 {
		return false
	}

	checkStr := address[start : start+4]

	if adv.SameDigits && isSameDigits(checkStr) {
		return true
	}
	if adv.SequentialDigits && isSequentialDigits(checkStr) {
		return true
	}
	if adv.SameLetters && isSameLetters(checkStr) {
		return true
	}
	if adv.SequentialLetters && isSequentialLetters(checkStr) {
		return true
	}

	return false
}

// 检查后缀位置的 Advanced 规则
func checkAdvancedAtSuffix(address string, adv AdvancedOptions) bool {
	if len(address) < 4 {
		return false
	}

	// 只检查最后4个字符
	checkStr := address[len(address)-4:]

	if adv.SameDigits && isSameDigits(checkStr) {
		return true
	}
	if adv.SequentialDigits && isSequentialDigits(checkStr) {
		return true
	}
	if adv.SameLetters && isSameLetters(checkStr) {
		return true
	}
	if adv.SequentialLetters && isSequentialLetters(checkStr) {
		return true
	}

	return false
}

// 辅助函数：检查字符串是否为连续相同数字
func isSameDigits(s string) bool {
	if len(s) < 4 {
		return false
	}
	first := s[0]
	if first < '0' || first > '9' {
		return false
	}
	for i := 1; i < 4; i++ {
		if s[i] != first {
			return false
		}
	}
	return true
}

// 辅助函数：检查字符串是否为连续顺序数字
func isSequentialDigits(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	for i := 0; i < 3; i++ {
		if s[i+1] != s[i]+1 {
			return false
		}
	}
	return true
}

// 辅助函数：检查字符串是否为连续相同字母
func isSameLetters(s string) bool {
	if len(s) < 4 {
		return false
	}
	first := s[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	for i := 1; i < 4; i++ {
		if s[i] != first {
			return false
		}
	}
	return true
}

// 辅助函数：检查字符串是否为连续顺序字母
func isSequentialLetters(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if !((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
			return false
		}
	}
	for i := 0; i < 3; i++ {
		if s[i+1] != s[i]+1 {
			return false
		}
	}
	return true
}

// 检查高级选项
func checkAdvanced(address string, config GenerateConfig) bool {
	adv := config.Advanced
	if !adv.SameDigits && !adv.SequentialDigits && !adv.SameLetters && !adv.SequentialLetters {
		return false
	}

	checkAddr := address
	if !adv.CaseSensitive {
		checkAddr = strings.ToLower(checkAddr)
	}

	if adv.SameDigits && hasSameDigits(checkAddr) {
		return true
	}
	if adv.SequentialDigits && hasSequentialDigits(checkAddr) {
		return true
	}
	if adv.SameLetters && hasSameLetters(checkAddr) {
		return true
	}
	if adv.SequentialLetters && hasSequentialLetters(checkAddr) {
		return true
	}

	return false
}

// 解析patterns
func parsePatterns(patterns string) []string {
	if patterns == "" {
		return []string{}
	}
	parts := strings.Split(patterns, ",")
	result := make([]string, 0)
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// 检查连续相同数字
func hasSameDigits(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		if str[i] >= '0' && str[i] <= '9' {
			if str[i] == str[i+1] && str[i] == str[i+2] && str[i] == str[i+3] {
				return true
			}
		}
	}
	return false
}

// 检查连续顺序数字
func hasSequentialDigits(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		if str[i] >= '0' && str[i] <= '9' {
			if str[i+1] == str[i]+1 && str[i+2] == str[i]+2 && str[i+3] == str[i]+3 {
				return true
			}
		}
	}
	return false
}

// 检查连续相同字母
func hasSameLetters(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		if (str[i] >= 'a' && str[i] <= 'z') || (str[i] >= 'A' && str[i] <= 'Z') {
			if str[i] == str[i+1] && str[i] == str[i+2] && str[i] == str[i+3] {
				return true
			}
		}
	}
	return false
}

// 检查连续顺序字母
func hasSequentialLetters(str string) bool {
	for i := 0; i <= len(str)-4; i++ {
		c := str[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			if str[i+1] == c+1 && str[i+2] == c+2 && str[i+3] == c+3 {
				return true
			}
		}
	}
	return false
}

// 获取匹配规则
func getMatchedRule(address string, config GenerateConfig) string {
	rules := make([]string, 0)
	patterns := parsePatterns(config.Patterns)

	// 检查 Pattern + MatchType 匹配
	for _, pattern := range patterns {
		checkAddr := address
		checkPattern := pattern
		if !config.Advanced.CaseSensitive {
			checkAddr = strings.ToLower(checkAddr)
			checkPattern = strings.ToLower(checkPattern)
		}

		testAddr := checkAddr
		if config.WalletType == "TRON" && config.MatchType == "Prefix" && len(testAddr) > 0 {
			testAddr = testAddr[1:]
		}

		matched := false
		matchType := ""
		switch config.MatchType {
		case "Prefix":
			if strings.HasPrefix(testAddr, checkPattern) {
				matched = true
				matchType = "Prefix"
			}
		case "Suffix":
			if strings.HasSuffix(checkAddr, checkPattern) {
				matched = true
				matchType = "Suffix"
			}
		case "Contains":
			if strings.Contains(checkAddr, checkPattern) {
				matched = true
				matchType = "Contains"
			}
		}

		if matched {
			rules = append(rules, fmt.Sprintf("Pattern: %s (%s)", pattern, matchType))
		}
	}

	// 检查 Advanced Options
	if config.Advanced.SameDigits && hasSameDigits(address) {
		rules = append(rules, "Same Digits (4+)")
	}
	if config.Advanced.SequentialDigits && hasSequentialDigits(address) {
		rules = append(rules, "Sequential Digits (4+)")
	}
	if config.Advanced.SameLetters && hasSameLetters(address) {
		rules = append(rules, "Same Letters (4+)")
	}
	if config.Advanced.SequentialLetters && hasSequentialLetters(address) {
		rules = append(rules, "Sequential Letters (4+)")
	}

	return strings.Join(rules, ", ")
}
