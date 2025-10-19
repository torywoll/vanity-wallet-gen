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

	jobID := "auto"
	job := &JobStatus{
		JobID:     jobID,
		Running:   true,
		Config:    config,
		Results:   make([]WalletResult, 0),
		StartTime: time.Now(),
	}

	filename := fmt.Sprintf("%s-%s.csv", config.WalletType, time.Now().Format("2006-01-02"))
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		fmt.Println("❌ Error creating CSV file:", err)
		return
	}
	defer file.Close()

	job.CSVFile = file
	job.CSVWriter = csv.NewWriter(file)
	defer job.CSVWriter.Flush()

	stat, _ := file.Stat()
	if stat.Size() == 0 {
		job.CSVWriter.Write([]string{"Address", "Private Key", "Matched Rule"})
		job.CSVWriter.Flush()
	}

	fmt.Printf("🎯 Auto mode started. Output: %s\n", filename)
	fmt.Printf("⚙️  Config: Type=%s, Match=%s, Threads=%d, MaxResults=%d\n",
		config.WalletType, config.MatchType, config.Threads, config.MaxResults)
	fmt.Println(runtime.GOMAXPROCS(0))
	runGeneration(job)

	fmt.Printf("\n✅ Generation completed!\n")
	fmt.Printf("📊 Generated: %d, Found: %d\n", job.Generated, job.Found)
	fmt.Printf("💾 Results saved to: %s\n", filename)
}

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
		Results:   make([]WalletResult, 0),
		StartTime: time.Now(),
	}

	filename := fmt.Sprintf("csv-%s.csv", time.Now().Format("2006-01-02"))
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		c.JSON(500, gin.H{"error": "Failed to create CSV file"})
		return
	}

	job.CSVFile = file
	job.CSVWriter = csv.NewWriter(file)

	stat, _ := file.Stat()
	if stat.Size() == 0 {
		job.CSVWriter.Write([]string{"Address", "Private Key", "Matched Rule"})
		job.CSVWriter.Flush()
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
	job.Running = false
	if job.CancelFunc != nil {
		job.CancelFunc()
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

func runGeneration(job *JobStatus) {
	var wg sync.WaitGroup
	resultChan := make(chan WalletResult, 100)
	stopChan := make(chan struct{})

	job.CancelFunc = func() {
		close(stopChan)
	}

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

				if job.JobID == "auto" {
					fmt.Printf("\r⚡ Speed: %d/s | Generated: %d | Found: %d/%d",
						atomic.LoadInt64(&job.PerSecond),
						atomic.LoadInt64(&job.Generated),
						atomic.LoadInt64(&job.Found),
						job.Config.MaxResults)
				}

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

	go func() {
		for result := range resultChan {
			job.mu.Lock()
			job.Results = append(job.Results, result)
			if job.CSVWriter != nil {
				job.CSVWriter.Write([]string{result.Address, result.PrivateKey, result.MatchedRule})
				job.CSVWriter.Flush()
			}
			job.mu.Unlock()
			atomic.AddInt64(&job.Found, 1)

			if atomic.LoadInt64(&job.Found) >= int64(job.Config.MaxResults) {
				close(stopChan)
				return
			}
		}
	}()

	for i := 0; i < job.Config.Threads; i++ {
		wg.Add(1)
		go worker(job, resultChan, stopChan, &wg)
	}

	wg.Wait()
	close(resultChan)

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
	checksum := h2[:4]

	addrWithChecksum := append(addrWithPrefix, checksum...)
	address := base58.Encode(addrWithChecksum)

	return WalletResult{
		Address:    address,
		PrivateKey: hex.EncodeToString(privKeyBytes),
	}
}

func checkMatch(address string, config GenerateConfig) bool {
	patterns := parsePatterns(config.Patterns)

	patternMatch := false
	if len(patterns) > 0 {
		patternMatch = checkPatternMatch(address, patterns, config)
	}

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
			testAddr = testAddr[1:]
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
		return checkAdvanced(address, config)
	}

	return false
}

func checkAdvancedAtPrefix(address string, adv AdvancedOptions, walletType string) bool {
	start := 0
	if walletType == "TRON" && len(address) > 0 {
		start = 1
	}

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

func checkAdvancedAtSuffix(address string, adv AdvancedOptions) bool {
	if len(address) < 4 {
		return false
	}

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

func getMatchedRule(address string, config GenerateConfig) string {
	rules := make([]string, 0)
	patterns := parsePatterns(config.Patterns)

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
