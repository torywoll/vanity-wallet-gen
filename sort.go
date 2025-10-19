package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"sort"
)

// --- 配置常量 ---
const (
	inputFilename   = "input.csv"
	outputFilename  = "output.csv"
	sortColumnIndex = 0 // 排序基于第一列（索引 0）

	// --- 排序模式选择 ---
	ModeTrailing     = "trailing"
	ModeLeading      = "leading"
	ModeMaxContained = "max_contained"
)

var sortMode = ModeMaxContained

// countTrailingSameChars 计算字符串末尾连续相同字符的个数
func countTrailingSameChars(s string) int {
	if s == "" {
		return 0
	}
	runes := []rune(s)
	n := len(runes)
	if n == 0 {
		return 0
	}

	lastChar := runes[n-1]
	count := 0
	for i := n - 1; i >= 0; i-- {
		if runes[i] == lastChar {
			count++
		} else {
			break
		}
	}
	return count
}

// countLeadingSameChars 计算字符串头部连续相同的字符的个数
func countLeadingSameChars(s string) int {
	if s == "" {
		return 0
	}
	runes := []rune(s)
	n := len(runes)
	if n == 0 {
		return 0
	}

	firstChar := runes[0]
	count := 0
	for i := 0; i < n; i++ {
		if runes[i] == firstChar {
			count++
		} else {
			break
		}
	}
	return count
}

// countMaxContainedSameChars 计算字符串中任意位置连续相同字符的最大个数
func countMaxContainedSameChars(s string) int {
	if s == "" {
		return 0
	}
	runes := []rune(s)
	n := len(runes)
	if n == 0 {
		return 0
	}

	maxCount := 0
	currentCount := 0
	var lastRune rune

	for i, r := range runes {
		if i == 0 {
			currentCount = 1
			lastRune = r
			maxCount = 1
			continue
		}

		if r == lastRune {
			currentCount++
		} else {
			currentCount = 1
			lastRune = r
		}

		if currentCount > maxCount {
			maxCount = currentCount
		}
	}
	return maxCount
}

// getSortValue 根据选定的模式获取排序值
func getSortValue(s string) int {
	switch sortMode {
	case ModeTrailing:
		return countTrailingSameChars(s)
	case ModeLeading:
		return countLeadingSameChars(s)
	case ModeMaxContained:
		return countMaxContainedSameChars(s)
	default:
		// 默认或错误模式下，按字符串长度排序或返回 0
		return 0
	}
}

func main() {
	fmt.Printf("当前排序模式: %s\n", sortMode)

	// 1. 读取 CSV 文件
	fmt.Printf("正在读取文件: %s\n", inputFilename)
	inputFile, err := os.Open(inputFilename)
	if err != nil {
		fmt.Printf("错误: 无法打开输入文件 %s: %v\n", inputFilename, err)
		return
	}
	defer inputFile.Close()

	reader := csv.NewReader(inputFile)
	// reader.FieldsPerRecord = -1 // 如果每行字段数不一致，可以取消注释

	records, err := reader.ReadAll()
	if err != nil {
		fmt.Printf("错误: 无法读取 CSV 数据: %v\n", err)
		return
	}

	if len(records) == 0 {
		fmt.Println("输入文件为空，无需排序。")
		return
	}

	// 假设第一行是标题
	header := records[0]
	data := records[1:]

	// 检查列数
	if len(header) <= sortColumnIndex {
		fmt.Printf("错误: CSV 文件中的列数不足以排序第 %d 列 (索引 %d)\n", sortColumnIndex+1, sortColumnIndex)
		return
	}

	// 2. 排序数据
	fmt.Println("正在根据自定义规则排序...")

	// 使用 sort.Slice 进行自定义排序 (降序)
	sort.Slice(data, func(i, j int) bool {
		// 容错处理：确保要访问的列存在
		strA := ""
		if len(data[i]) > sortColumnIndex {
			strA = data[i][sortColumnIndex]
		}

		strB := ""
		if len(data[j]) > sortColumnIndex {
			strB = data[j][sortColumnIndex]
		}

		// 计算连续相同字符的个数
		countA := getSortValue(strA)
		countB := getSortValue(strB)

		// 降序排序: countA > countB 返回 true，即 A 应该排在 B 前面
		if countA != countB {
			return countA > countB
		}

		// 如果个数相同，则按第一列字符串内容升序排序（作为次要排序键）
		return strA < strB
	})

	// 3. 将标题和排序后的数据合并
	sortedRecords := make([][]string, 0, len(records))
	sortedRecords = append(sortedRecords, header)
	sortedRecords = append(sortedRecords, data...)

	// 4. 写入新的 CSV 文件
	fmt.Printf("正在写入结果到文件: %s\n", outputFilename)
	outputFile, err := os.Create(outputFilename)
	if err != nil {
		fmt.Printf("错误: 无法创建输出文件 %s: %v\n", outputFilename, err)
		return
	}
	defer outputFile.Close()

	writer := csv.NewWriter(outputFile)
	err = writer.WriteAll(sortedRecords)
	if err != nil {
		fmt.Printf("错误: 无法写入 CSV 数据: %v\n", err)
		return
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		fmt.Printf("错误: 写入 CSV 时出错: %v\n", err)
		return
	}

	fmt.Println("排序完成。")
}
