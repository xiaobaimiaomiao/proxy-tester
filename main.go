package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type ProxySource struct {
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url,omitempty"`
	Path string `json:"path,omitempty"`
}

type Config struct {
	TestURL        string        `json:"test_url"`
	Concurrency    int           `json:"concurrency"`
	TimeoutSeconds int           `json:"timeout_seconds"`
	Sources        []ProxySource `json:"sources"`
}

type ProxyItem struct {
	Address   string
	ProxyType string
	Source    string
}

type Result struct {
	Proxy string
	Type  string
	Valid bool
}

func loadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var config Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&config); err != nil {
		return nil, err
	}

	if config.TestURL == "" {
		config.TestURL = "https://github.com"
	}
	if config.Concurrency <= 0 {
		config.Concurrency = 20
	}
	if config.TimeoutSeconds <= 0 {
		config.TimeoutSeconds = 10
	}

	return &config, nil
}

func fetchProxiesFromURL(sourceURL string) ([]string, error) {
	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	resp, err := client.Get(sourceURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP 状态码：%d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return parseProxyLines(string(body)), nil
}

func fetchProxiesFromFile(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var lines []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			lines = append(lines, line)
		}
	}

	return lines, scanner.Err()
}

func parseProxyLines(content string) []string {
	var proxies []string
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" && isValidProxyFormat(line) {
			proxies = append(proxies, line)
		}
	}
	return proxies
}

func isValidProxyFormat(proxy string) bool {
	cleanProxy := proxy
	if strings.HasPrefix(proxy, "socks5://") || strings.HasPrefix(proxy, "socks4://") ||
		strings.HasPrefix(proxy, "http://") || strings.HasPrefix(proxy, "https://") {
		cleanProxy = strings.SplitN(proxy, "://", 2)[1]
	}

	parts := strings.Split(cleanProxy, ":")
	if len(parts) != 2 {
		return false
	}

	return true
}

func determineProxyType(proxyLine, sourceType string) string {
	if strings.HasPrefix(proxyLine, "socks5://") {
		return "socks5"
	}
	if strings.HasPrefix(proxyLine, "socks4://") {
		return "socks4"
	}
	if strings.HasPrefix(proxyLine, "https://") {
		return "http"
	}
	if strings.HasPrefix(proxyLine, "http://") {
		return "http"
	}

	switch strings.ToLower(strings.TrimSpace(sourceType)) {
	case "socks4":
		return "socks4"
	case "socks5":
		return "socks5"
	case "http":
		return "http"
	default:
		return "http"
	}
}

func formatProxyAddress(proxyLine, proxyType string) string {
	if strings.HasPrefix(proxyLine, "socks5://") || strings.HasPrefix(proxyLine, "socks4://") ||
		strings.HasPrefix(proxyLine, "http://") || strings.HasPrefix(proxyLine, "https://") {
		return proxyLine
	}

	switch proxyType {
	case "socks4":
		return fmt.Sprintf("socks4://%s", proxyLine)
	case "socks5":
		return fmt.Sprintf("socks5://%s", proxyLine)
	default:
		return fmt.Sprintf("http://%s", proxyLine)
	}
}

func loadAllProxies(config *Config) ([]ProxyItem, error) {
	var allProxies []ProxyItem

	fmt.Println("正在从所有源拉取代理列表...")

	for _, source := range config.Sources {
		var proxyLines []string
		var err error

		if source.URL != "" {
			fmt.Printf("  - 从 URL 获取 %s: %s\n", source.Name, source.URL)
			proxyLines, err = fetchProxiesFromURL(source.URL)
			if err != nil {
				fmt.Printf("    获取失败：%v\n", err)
				continue
			}
		} else if source.Path != "" {
			fmt.Printf("  - 从文件获取 %s: %s\n", source.Name, source.Path)
			proxyLines, err = fetchProxiesFromFile(source.Path)
			if err != nil {
				fmt.Printf("    获取失败：%v\n", err)
				continue
			}
		} else {
			continue
		}

		fmt.Printf("    获取到 %d 个代理\n", len(proxyLines))

		for _, line := range proxyLines {
			proxyType := determineProxyType(line, source.Type)
			allProxies = append(allProxies, ProxyItem{
				Address:   line,
				ProxyType: proxyType,
				Source:    source.Name,
			})
		}
	}

	fmt.Printf("\n总共获取到 %d 个代理，开始测试...\n\n", len(allProxies))
	return allProxies, nil
}

func testProxy(item ProxyItem, testURL string, timeout time.Duration) Result {
	proxyURLStr := formatProxyAddress(item.Address, item.ProxyType)

	proxyURL, err := url.Parse(proxyURLStr)
	if err != nil {
		return Result{Proxy: item.Address, Type: item.ProxyType, Valid: false}
	}

	transport := &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: nil,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", testURL, nil)
	if err != nil {
		return Result{Proxy: item.Address, Type: item.ProxyType, Valid: false}
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36 Edg/148.0.0.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9,zh-CN;q=0.8,zh;q=0.7")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Sec-Ch-Ua", "\"Not_A Brand\";v=\"8\", \"Chromium\";v=\"120\", \"Microsoft Edge\";v=\"120\"")
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", "\"Windows\"")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-User", "?1")

	resp, err := client.Do(req)
	if err != nil {
		return Result{Proxy: item.Address, Type: item.ProxyType, Valid: false}
	}
	defer resp.Body.Close()

	return Result{
		Proxy: formatProxyAddress(item.Address, item.ProxyType),
		Type:  item.ProxyType,
		Valid: resp.StatusCode == 200,
	}
}

func testAllProxies(proxies []ProxyItem, config *Config) ([]string, []string) {
	var (
		mu         sync.Mutex
		validList  []string
		invalidCnt int
		testedCnt  int
		wg         sync.WaitGroup
		proxyChan  = make(chan ProxyItem, len(proxies))
		total      = len(proxies)
	)

	numWorkers := config.Concurrency
	if numWorkers <= 0 {
		numWorkers = 20
	}

	timeout := time.Duration(config.TimeoutSeconds) * time.Second

	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range proxyChan {
				result := testProxy(item, config.TestURL, timeout)
				mu.Lock()
				testedCnt++
				current := testedCnt
				if result.Valid {
					validList = append(validList, result.Proxy)
					fmt.Printf("[成功] [%d/%d] %s\n", current, total, result.Proxy)
				} else {
					invalidCnt++
				}
				mu.Unlock()
			}
		}()
	}

	for _, item := range proxies {
		proxyChan <- item
	}
	close(proxyChan)

	wg.Wait()

	return validList, nil
}

func saveProxies(proxies []string, filename string) error {
	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := bufio.NewWriter(file)
	seen := make(map[string]bool)
	for _, proxy := range proxies {
		if !seen[proxy] {
			fmt.Fprintln(writer, proxy)
			seen[proxy] = true
		}
	}
	return writer.Flush()
}

func main() {
	configFile := "config.json"
	if len(os.Args) > 1 {
		configFile = os.Args[1]
	}

	config, err := loadConfig(configFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置文件失败：%v\n", err)
		os.Exit(1)
	}

	allProxies, err := loadAllProxies(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载代理失败：%v\n", err)
		os.Exit(1)
	}

	if len(allProxies) == 0 {
		fmt.Println("未获取到任何代理")
		os.Exit(0)
	}

	validProxies, _ := testAllProxies(allProxies, config)

	fmt.Printf("\n========== 测试完成 ==========\n")
	fmt.Printf("总计测试：%d, 有效：%d\n", len(allProxies), len(validProxies))

	if len(validProxies) > 0 {
		byType := make(map[string][]string)
		for _, proxy := range validProxies {
			if strings.HasPrefix(proxy, "socks5://") {
				byType["socks5"] = append(byType["socks5"], proxy)
			} else if strings.HasPrefix(proxy, "socks4://") {
				byType["socks4"] = append(byType["socks4"], proxy)
			} else {
				byType["http"] = append(byType["http"], proxy)
			}
		}

		for ptype, plist := range byType {
			filename := fmt.Sprintf("working-proxies-%s.txt", ptype)
			if err := saveProxies(plist, filename); err != nil {
				fmt.Printf("保存 %s 代理失败：%v\n", ptype, err)
			} else {
				fmt.Printf("已保存 %s 代理到 %s (%d 个)\n", ptype, filename, len(plist))
			}
		}

		if err := saveProxies(validProxies, "working-proxies-all-tested.txt"); err != nil {
			fmt.Printf("保存汇总文件失败：%v\n", err)
		} else {
			fmt.Printf("已保存所有有效代理到 working-proxies-all-tested.txt (%d 个)\n", len(validProxies))
		}

		if err := saveProxies(validProxies, "working-proxies.txt"); err != nil {
			fmt.Printf("保存 sk专用 用文件失败：%v\n", err)
		} else {
			fmt.Println("已生成 sk专用 用代理文件：working-proxies.txt")
		}
	} else {
		fmt.Println("\n未找到任何可用代理")
	}
}
