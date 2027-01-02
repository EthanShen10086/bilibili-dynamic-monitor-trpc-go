package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func CheckConfig(ctx context.Context, root string, probe bool) error {
	cfg, err := LoadConfig(root)
	if err != nil {
		return err
	}
	fmt.Printf("环境：%s\nmid：%d\n卡片标题：%s\n轮询：%s\n数据库：%s\n", cfg.AppEnv, cfg.Mid, cfg.Name(""), cfg.Interval, cfg.SQLitePath)
	if cfg.Webhook == "" {
		fmt.Println("飞书：还没有 Webhook。把群机器人地址写入 .env 后才能发消息。")
	} else {
		fmt.Println("飞书：Webhook 已配置。")
	}
	if cfg.AppID == "" || cfg.AppSecret == "" {
		fmt.Println("配图：还没有飞书应用凭证。卡片仍会发文字，图片要等 FEISHU_APP_ID 和 FEISHU_APP_SECRET 就绪后才能上传预览。")
	} else {
		fmt.Println("配图：应用凭证已配置，发送时会把图片上传成可预览的 image_key。")
	}
	if !cfg.TranscriptEnabled {
		fmt.Println("转写：未启用。新视频仍只发飞书卡片。")
	} else {
		fmt.Printf("转写：已启用，目标 %s，超时 %s。\n", cfg.TranscriptTarget, cfg.TranscriptTimeout)
	}
	if !probe {
		return nil
	}
	app, err := prepare(root)
	if err != nil {
		return err
	}
	defer func() { logClose(app.Store.Close()) }()
	items, err := app.Source.List(ctx, cfg.Mid)
	if err != nil {
		return err
	}
	fmt.Printf("最新 %d 条里的前 3 条：\n", len(items))
	n := 3
	if len(items) < n {
		n = len(items)
	}
	for i := 0; i < n; i++ {
		fmt.Printf("%d. %s\n   https://www.bilibili.com/opus/%s\n", i+1, items[i].Summary, items[i].ID)
	}
	detail, err := app.Source.Detail(ctx, items[0].ID)
	if err != nil {
		return err
	}
	fmt.Printf("B 站昵称：%s\n最新正文开头：%s\n", detail.Author, detail.Summary)
	return nil
}

func TestNotification(ctx context.Context, root string) error {
	return withSendLock(root, func() error {
		return testNotification(ctx, root)
	})
}

func testNotification(ctx context.Context, root string) error {
	cfg, err := LoadConfig(root)
	if err != nil {
		return err
	}
	if cfg.Webhook == "" {
		return fmt.Errorf("还没有配置飞书 Webhook")
	}
	return feishu{Webhook: cfg.Webhook, Secret: cfg.Secret}.Send(ctx, card{
		Template: "blue",
		Title:    "动态监控已接通",
		Body:     "这是一条测试消息，用来确认这个群能收到提醒。不是博主的新动态。",
		Link:     "https://space.bilibili.com/" + strconv.FormatInt(cfg.Mid, 10) + "/dynamic",
	})
}

func ParseCatchup(args []string) (int, bool, error) {
	limit := 5
	force := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--force":
			force = true
		case "--limit":
			if i+1 >= len(args) {
				return 0, false, fmt.Errorf("catchup --limit 需要一个数字")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > 20 {
				return 0, false, fmt.Errorf("catchup --limit 取 1 到 20")
			}
			limit = n
			i++
		default:
			return 0, false, fmt.Errorf("未知参数 %s", args[i])
		}
	}
	return limit, force, nil
}

func Catchup(ctx context.Context, root string, limit int, force bool) error {
	return withSendLock(root, func() error {
		return catchup(ctx, root, limit, force)
	})
}

func catchup(ctx context.Context, root string, limit int, force bool) error {
	app, err := prepare(root)
	if err != nil {
		return err
	}
	defer func() { logClose(app.Store.Close()) }()
	items, err := app.Source.List(ctx, app.Config.Mid)
	if err != nil {
		return err
	}
	if limit > len(items) {
		limit = len(items)
	}
	sent := 0
	for i := 0; i < limit; i++ {
		queued, err := catchupItem(ctx, app, items[i], force)
		if err != nil {
			return err
		}
		if queued {
			sent++
		}
	}
	if sent == 0 {
		fmt.Println("这几条已经发过，没有新的要补。加上 --force 会再发一次。")
		return nil
	}
	if err := app.flush(ctx); err != nil {
		return err
	}
	fmt.Printf("已补发 %d 条。\n", sent)
	return nil
}

func catchupItem(ctx context.Context, app *app, item post, force bool) (bool, error) {
	current, err := app.Source.Detail(ctx, item.ID)
	if err != nil {
		return false, err
	}
	mergeCatchupListFields(&current, item)
	known, ok, err := app.Store.Get(current.ID)
	if err != nil {
		return false, err
	}
	hash := fingerprint(current)
	if ok && !force && known.NotifiedHash == hash {
		return false, nil
	}
	previous := post{}
	kind := "new"
	if ok && known.Text != "" && known.Text != current.Text {
		kind = "edit"
		previous = known.post
	}
	saved := row{post: current, Hash: hash, DetailAt: app.now()}
	if ok {
		saved.NotifiedHash = known.NotifiedHash
	}
	if err := app.Store.Save(saved); err != nil {
		return false, err
	}
	return true, app.enqueue(kind, current, previous)
}

func mergeCatchupListFields(current *post, item post) {
	if item.Jump != "" {
		current.Jump = item.Jump
	}
	if item.Video {
		current.Video = true
		if current.Duration == 0 {
			current.Duration = item.Duration
		}
		if current.Bvid == "" {
			current.Bvid = item.Bvid
		}
	}
	current.Images = mergeImages(current.Images, item.Images)
}

func ReadStatusText(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "var", "status.json"))
	if err != nil {
		return "", fmt.Errorf("还没有状态文件，服务可能没启动")
	}
	var s Status
	if json.Unmarshal(b, &s) != nil {
		return "", fmt.Errorf("状态文件无法解析")
	}
	redactStatus(&s)
	wh := "未配置"
	if s.Webhook {
		wh = "已配置"
	}
	img := "未配置"
	if s.ImageUpload {
		img = "已配置"
	}
	errText := s.LastError
	if errText == "" {
		errText = "无"
	}
	lastOK := "尚未成功"
	if !s.LastListOK.IsZero() {
		lastOK = s.LastListOK.Format(timeFormat)
	}
	next := "未知"
	if !s.NextPollAt.IsZero() {
		next = s.NextPollAt.Format(timeFormat)
	}
	wait := s.WaitSeconds
	if wait == 0 {
		wait = s.Interval
	}
	running := "否"
	if s.Running {
		running = "是"
	}
	pid := "—"
	if s.PID > 0 {
		pid = strconv.Itoa(s.PID)
	}
	lastLine := s.LastText
	if s.LastDuration != "" {
		lastLine += "（视频时长 " + s.LastDuration + "）"
	}
	emptyList := "无"
	if s.EmptyListStreak > 0 {
		since := "未知"
		if !s.EmptyListSince.IsZero() {
			since = s.EmptyListSince.Format(timeFormat)
		}
		emptyList = fmt.Sprintf("连续 %d 次（自 %s）", s.EmptyListStreak, since)
	}
	return fmt.Sprintf("运行中：%s\n进程 PID：%s\n卡片标题：%s\nB站昵称：%s\n跟踪：%d\n待发送：%d\n置顶：%s\n最近一条非置顶：%s\n飞书：%s\n配图上传：%s\n最近成功拉到列表：%s\n空列表连续失败：%s\n当前等待：%d 秒\n下次大约：%s\n最近错误：%s\n更新时间：%s",
		running, pid, s.CardName, s.Author, s.Tracked, s.Pending, s.Pinned, lastLine, wh, img, lastOK, emptyList, wait, next, errText, s.UpdatedAt.Format(timeFormat)), nil
}

func serviceHealth(root string) error {
	if line := serviceManagerLine(); line != "" {
		fmt.Println(line)
	}
	text, err := ReadStatusText(root)
	if err != nil {
		return err
	}
	fmt.Println(text)
	s, err := ReadStatus(root)
	if err != nil {
		return err
	}
	return s.Health(time.Now())
}

func ReadStatus(root string) (Status, error) {
	b, err := os.ReadFile(filepath.Join(root, "var", "status.json"))
	if err != nil {
		return Status{}, fmt.Errorf("还没有状态文件，服务可能没启动")
	}
	var s Status
	if json.Unmarshal(b, &s) != nil {
		return Status{}, fmt.Errorf("状态文件无法解析")
	}
	redactStatus(&s)
	return s, nil
}

const timeFormat = "2006-01-02 15:04:05"
