# vanity-wallet-gen
该系统用于生成加密货币钱包的“靓号”地址（Vanity Address）， 通过自定义匹配规则（前缀/后缀/包含等）批量生成符合条件的钱包地址。 支持多种加密货币类型（BTC、ETH、TRON）Vanity Address gen  Cryptocurrency Vanity Address  Crypto Wallet gen  Bitcoin Vanity Address  Ethereum Vanity Address  TRON Vanity Address

# 加密货币钱包靓号生成系统

完整的前后端分离架构，支持 BTC、ETH、TRON 钱包靓号生成。

## 💻 运行提示 (Important Note)

**<font color="red">安装好依赖, 请在离线环境下运行生成程序!!</font>**

##  项目结构

```
vanity-wallet-gen/
├── main.go           # Go后端主程序 配合前端使用
├── main_s.go         # Go无界面主程序
├── go.mod            # Go依赖管理
├── index.html        # 前端页面
└── README.md         # 本文档
```

##  快速开始

### 1. 安装 Go 环境

确保已安装 Go 1.21 或更高版本：

```bash
go version
```

### 2. 初始化项目

```bash
# 创建项目目录
mkdir vanity-wallet-gen
cd vanity-wallet-gen

# 将 main.go、go.mod、index.html 放入目录

# 下载依赖
go mod download
go mod tidy
```

### 3. 运行服务

```bash
go run main.go
```
或直接运行读取配置文件的版本：
在同路径下创建config.json文件，内容如下：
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
启动
```bash
go run main_s.go
```

服务启动后访问：**http://localhost:8080**

### 4. 编译二进制文件（可选）

```bash
# Linux/Mac
go build -o vanity-wallet-gen main.go

# Windows
go build -o vanity-wallet-gen.exe main.go

# 运行编译后的程序
./vanity-wallet-gen
```

## 🔧 API 接口文档

### Base URL
```
http://localhost:8080/api/v1
```

### 1️⃣ 启动生成任务

**POST** `/generate`

**请求体：**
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

**响应：**
```json
{
  "status": "started",
  "job_id": "a3f1c0c8",
  "start_time": "2025-10-18T10:30:00Z"
}
```

### 2️⃣ 停止任务

**POST** `/stop`

**请求体：**
```json
{
  "job_id": "a3f1c0c8"
}
```

**响应：**
```json
{
  "status": "stopped"
}
```

### 3️⃣ 获取任务状态

**GET** `/status?job_id=a3f1c0c8`

**响应：**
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

### 4️⃣ 下载结果

**GET** `/download?job_id=a3f1c0c8&format=json`

返回文件下载（JSON 或 CSV 格式）

## 📝 匹配规则说明

### Pattern 匹配
- **Prefix**: 地址前缀匹配（TRON 从 T 之后开始）
- **Suffix**: 地址后缀匹配
- **Contains**: 地址包含指定字符串

### Advanced Options
- **Case Sensitive**: 大小写敏感
- **Same Digits (4+)**: 4个或以上连续相同数字（如：1111、8888）
- **Sequential Digits (4+)**: 4个或以上连续顺序数字（如：1234、5678）
- **Same Letters (4+)**: 4个或以上连续相同字母（如：aaaa、ZZZZ）
- **Sequential Letters (4+)**: 4个或以上连续顺序字母（如：abcd、WXYZ）

### 组合逻辑

**无 Pattern 时：**
```
AdvancedOptions (SameDigits || SequentialDigits || SameLetters || SequentialLetters)
```
必须启用至少一个 Advanced Option，否则无法匹配。

**有 Pattern 时：**
```
(Pattern && MatchType) || AdvancedOptions
```
- Pattern 必须同时满足指定的 MatchType（Prefix/Suffix/Contains）
- 或者满足任一 Advanced Option

**示例：**
- Pattern=`888`, MatchType=`Suffix`, Advanced=`Same Digits`
  - ✅ `TXXXabc888` - 满足 Pattern && Suffix
  - ✅ `TXX1111abc` - 满足 Same Digits (4+)
  - ❌ `TXX888abc` - Pattern 不在 Suffix 位置
  - ❌ `TXXXabc12` - 既不满足 Pattern，也不满足 Advanced

## ⚙️ 配置说明

### 参数说明

| 参数 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| patterns | string | "" | 逗号分隔的匹配模式 |
| wallet_type | string | TRON | BTC/ETH/TRON |
| match_type | string | Prefix | Prefix/Suffix/Contains |
| max_results | int | 10 | 最大结果数量 |
| threads | int | 4 | 并发线程数（建议 1-16） |
| output_format | string | json | json/csv |

### 性能优化建议

1. **线程数设置**：
   - 单核 CPU：2-4 线程
   - 多核 CPU：4-8 线程
   - 高性能服务器：8-16 线程

2. **模式难度**：
   - 简单模式（1-2字符）：秒级
   - 中等模式（3-4字符）：分钟级
   - 困难模式（5+字符）：小时到天级

3. **资源消耗**：
   - CPU：高强度计算
   - 内存：低消耗（<100MB）
   - 网络：仅API通信

## 🔒 安全提示

⚠️ **重要：生成的私钥请妥善保管！**

- 私钥泄露将导致资产丢失
- 建议在离线环境生成重要钱包
- 导出文件请加密存储
- 测试用途请使用测试网络

## 🛠️ 常见问题

### 1. 依赖安装失败

```bash
# 使用中国代理
go env -w GOPROXY=https://goproxy.cn,direct
go mod download
```

### 2. 跨域问题

后端已配置 CORS，如遇问题检查：
- 前端访问地址是否为 http://localhost:8080
- 浏览器是否启用了跨域限制

### 3. 生成速度慢

- 增加线程数
- 降低匹配难度（减少字符数）
- 使用性能更好的 CPU

### 4. 端口被占用

修改 `main.go` 最后一行：
```go
r.Run(":8080")  // 改为其他端口，如 :9090
```

## 📊 性能基准

测试环境：Macbook Air M2

| 钱包类型 | 线程数 | 每秒生成量 |
|----------|--------|------------|
| BTC | 8 | ~80,500 |
| ETH | 8 | ~100,000 |
| TRON | 8 | ~100,500 |

测试环境：Mac Mini M4

| 钱包类型 | 线程数 | 每秒生成量 |
|----------|--------|------------|
| BTC | 10 | ~190,000 |
| ETH | 10 | ~200,000 |
| TRON | 10 | ~190,000 |

## 🔗 技术栈

**后端：**
- Go 1.21+
- Gin Web Framework
- btcsuite/btcd (BTC)
- go-ethereum (ETH)
- base58 (TRON)

**前端：**
- HTML5 + Tailwind CSS
- 原生 JavaScript
- Fetch API

## 📄 License

GNU General Public License v3.0

## 🤝 贡献

欢迎提交 Issue 和 Pull Request！

## ☕ 捐赠支持 (Donations)

您的支持是我持续开发和维护这个项目的最大动力！如果您觉得这个项目对您有所帮助，欢迎捐赠来支持我的工作。

接受 **TRON (TRX)** 捐赠。

**🚀 TRON (TRX) 捐赠地址 (Nice Address Preferred):**
TK77hxeLPTCDd1fVGbVSJdbuQPD4DrTory

---

**免责声明**：本工具仅供学习和研究使用，使用者需自行承担使用风险。