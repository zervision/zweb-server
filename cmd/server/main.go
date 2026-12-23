package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/gin-gonic/gin"

	"strings"
	accessapp "zweb-server/internal/application/access"
	accesstokenapp "zweb-server/internal/application/accesstoken"
	"zweb-server/internal/application/auth"
	catalogapp "zweb-server/internal/application/catalog"
	channelapp "zweb-server/internal/application/channel"
	clientcatalogapp "zweb-server/internal/application/clientcatalog"
	controlapp "zweb-server/internal/application/control"
	deviceapp "zweb-server/internal/application/device"
	dictapp "zweb-server/internal/application/dict"
	eventapp "zweb-server/internal/application/event"
	gbconfigapp "zweb-server/internal/application/gbconfig"
	infraapp "zweb-server/internal/application/infra"
	mapcfgapp "zweb-server/internal/application/mapcfg"
	mediaapp "zweb-server/internal/application/media"
	onvifapp "zweb-server/internal/application/onvif"
	playbackapp "zweb-server/internal/application/playback"
	"zweb-server/internal/application/playurl"
	previewapp "zweb-server/internal/application/preview"
	recordapp "zweb-server/internal/application/record"
	roleapp "zweb-server/internal/application/role"
	userapp "zweb-server/internal/application/user"
	"zweb-server/internal/config"
	domaingbconfig "zweb-server/internal/domain/gbconfig"
	"zweb-server/internal/gbsip"
	"zweb-server/internal/infrastructure/configfile"
	"zweb-server/internal/infrastructure/mediaclient"
	"zweb-server/internal/infrastructure/netprobe"
	"zweb-server/internal/infrastructure/onvifdrv"
	"zweb-server/internal/infrastructure/persistence"
	"zweb-server/internal/infrastructure/playsecret"
	"zweb-server/internal/infrastructure/redisprobe"
	"zweb-server/internal/infrastructure/redisstore"
	"zweb-server/internal/infrastructure/storageclient"
	"zweb-server/internal/infrastructure/token"
	httpiface "zweb-server/internal/interfaces/http"
	"zweb-server/internal/interfaces/http/handler"
)

// playSecretMgr 播放验签密钥管理器（仅 url_sign_enable 开启时非空）。
var playSecretMgr *playsecret.Manager

// seedGBConfigFromFile 首次启动（库中无国标配置）时用配置文件 gb28181 段初始化数据库。
// 已存在配置不覆盖（页面保存过的以库为准）。
func seedGBConfigFromFile(cfg *config.Config, repo *persistence.GBConfigRepository) {
	g := cfg.GB28181
	if !g.Enable || g.DeviceID == "" || strings.Contains(g.DeviceID, "CHANGE_ME") {
		return
	}
	cur, err := repo.Get()
	if err != nil {
		log.Printf("读取国标配置失败: %v", err)
		return
	}
	if cur != nil && cur.DeviceID != "" {
		return
	}
	if err := repo.Update(&domaingbconfig.Config{
		IP:                 g.IP,
		Port:               g.Port,
		Domain:             g.Domain,
		DeviceID:           g.DeviceID,
		Password:           g.Password,
		Alarm:              g.Alarm,
		RequirePreRegister: g.RequirePreRegister,
		Transport:          g.Transport,
		StreamMode:         g.StreamMode,
		AutoMountCatalog:   g.AutoMountCatalog,
		CatalogWithRegion:  g.CatalogWithRegion,
	}); err != nil {
		log.Printf("初始化国标配置失败: %v", err)
		return
	}
	log.Printf("已按配置文件 gb28181 段初始化国标 SIP 配置（device_id=%s）", g.DeviceID)
}

// secondsOr 把非正的秒数替换为默认值并转为 time.Duration。
func secondsOr(v, def int) time.Duration {
	if v <= 0 {
		v = def
	}
	return time.Duration(v) * time.Second
}

// pushPlaySecret 把当前密钥（含轮换宽限的上一把）下发给所有在线 ZMS 节点。
func pushPlaySecret(ctx context.Context, mediaSvc *mediaapp.Service, cli *mediaclient.ZMSClient, mgr *playsecret.Manager) {
	cur, prev, ok := mgr.Secrets()
	if !ok {
		return
	}
	nodes, err := mediaSvc.ListMediaServers()
	if err != nil {
		log.Printf("下发播放验签密钥：读取媒体节点失败: %v", err)
		return
	}
	for _, n := range nodes {
		if !n.Online || n.IP == "" || n.HTTPPort <= 0 {
			continue
		}
		if err := cli.SetPlaySecret(ctx, n.IP, n.HTTPPort, n.Secret, cur, prev); err != nil {
			log.Printf("下发播放验签密钥到 ZMS(%s:%d) 失败: %v", n.IP, n.HTTPPort, err)
		}
	}
}

// version 由构建时 -ldflags "-X main.version=<ver>" 注入。
var version = "dev"

func main() {
	cfgPath := flag.String("config", "configs/config.yaml", "配置文件路径")
	showVersion := flag.Bool("version", false, "打印版本号后退出")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	gin.SetMode(cfg.Server.Mode)
	playurl.SetPublicBase(cfg.Server.PublicURL)

	db, err := persistence.Open(cfg.MySQL)
	if err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}

	issuer := token.NewIssuer(cfg.JWT.Secret)
	userRepo := persistence.NewUserRepository(db)
	authSvc := auth.NewService(userRepo, issuer, time.Duration(cfg.JWT.ExpireHours)*time.Hour)
	authHandler := handler.NewAuthHandler(authSvc)

	deviceRepo := persistence.NewDeviceRepository(db)
	channelRepo := persistence.NewChannelRepository(db)
	dictRepo := persistence.NewDictRepository(db)
	eventRepo := persistence.NewEventRepository(db)
	gbCfgRepo := persistence.NewGBConfigRepository(db)
	mediaRepo := persistence.NewMediaRepository(db)
	recordRepo := persistence.NewRecordRepository(db)
	infraRepo := persistence.NewInfraRepository(db)
	catalogRepo := persistence.NewCatalogRepository(db)
	mapConfigRepo := persistence.NewMapConfigRepository(db)
	roleRepo := persistence.NewRoleRepository(db)
	accessTokenRepo := persistence.NewAccessTokenRepository(db)
	gbCodeSeqRepo := persistence.NewGBCodeSeqRepository(db)
	seedGBConfigFromFile(cfg, gbCfgRepo)
	gbConfigSvc := gbconfigapp.NewService(gbCfgRepo)
	gbConfigSvc.SetRegionProvider(catalogRepo)
	catalogSvc := catalogapp.NewService(catalogRepo, gbCfgRepo)
	catalogSvc.SetSeqRepository(gbCodeSeqRepo)

	// GB28181 SIP 服务器（读 zws_gb_sip_config；配置不全则跳过）。
	var sender accessapp.Sender
	var sipMgr *gbsip.Manager
	if gbCfg, err := gbCfgRepo.Get(); err != nil {
		log.Printf("读取国标 SIP 配置失败: %v", err)
	} else if gbCfg != nil && gbCfg.DeviceID != "" && gbCfg.Port > 0 {
		mgr, err := gbsip.New(gbsip.Config{
			ID:                 gbCfg.DeviceID,
			Domain:             gbCfg.Domain,
			Password:           gbCfg.Password,
			IP:                 gbCfg.IP,
			Port:               gbCfg.Port,
			RequirePreRegister: gbCfg.RequirePreRegister,
		})
		if err != nil {
			log.Printf("SIP 服务器初始化失败: %v", err)
		} else {
			sipMgr = mgr
			sender = mgr
		}
	} else {
		log.Printf("跳过 GB28181 SIP：zws_gb_sip_config 未配置")
	}

	// ONVIF（主动接入）：鉴权 + profile 发现落通道 + 心跳探活 + PullPoint 事件订阅。
	onvifSvc := onvifapp.NewService(deviceRepo, channelRepo, eventRepo, onvifdrv.NewFactory())
	onvifSvc.SetLogger(log.Printf)

	accessSvc := accessapp.NewService(deviceRepo, channelRepo, eventRepo, sender, onvifAccessAdapter{svc: onvifSvc})
	accessSvc.SetCatalogAutomount(catalogAutomountAdapter{catalog: catalogSvc})
	if sipMgr != nil {
		sipMgr.SetHooks(accessSvc)
		go func() {
			if err := sipMgr.Start(context.Background()); err != nil {
				log.Printf("SIP 监听失败: %v", err)
			}
		}()
		log.Printf("GB28181 SIP 已启动: %s (ID=%s)", sipMgr.LocalIP(), sipMgr.Config().ID)
	}

	// ONVIF 后台：扫描启用设备拉起「心跳 + 事件拉取」协程；心跳超时置离线。
	go onvifSvc.Run(context.Background())
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if n, err := onvifSvc.SweepOffline(90 * time.Second); err != nil {
				log.Printf("ONVIF 离线巡检失败: %v", err)
			} else if n > 0 {
				log.Printf("ONVIF 离线巡检：%d 台设备心跳超时置离线", n)
			}
		}
	}()

	// 离线巡检：GB28181 设备 last_seen 超出窗口即置离线（纯 DB 判定，无需 Redis）。
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if n, err := accessSvc.SweepOffline(accessapp.SwitchOfflineWindow); err != nil {
				log.Printf("离线巡检失败: %v", err)
			} else if n > 0 {
				log.Printf("离线巡检：%d 台设备心跳超时置离线", n)
			}
		}
	}()

	// 订阅续订：周期刷新临近到期的 GB 订阅，避免设备推送中途失效。
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if err := accessSvc.RenewSubscriptions(15 * time.Second); err != nil {
				log.Printf("订阅续订失败: %v", err)
			}
		}
	}()

	eventSvc := eventapp.NewService(eventRepo)
	mediaSvc := mediaapp.NewService(mediaRepo)

	// 预览：GB28181 取流编排（开 RTP → SIP INVITE → 播放地址）。
	mediaClient := mediaclient.NewZMSClient()

	// 播放地址防盗链签名（默认关闭）。开启后：下发地址带 token/exp；周期把密钥推给在线 ZMS。
	if cfg.PlaySign.Enable {
		opt := playsecret.Options{
			Key:    cfg.PlaySign.SecretRedisKey,
			TTL:    secondsOr(cfg.PlaySign.TokenTTLSeconds, 300),
			Rotate: time.Duration(cfg.PlaySign.RotateHours) * time.Hour,
			Grace:  time.Duration(cfg.PlaySign.GraceSeconds) * time.Second,
		}
		playSecretMgr = playsecret.New(redisstore.New(cfg.Redis), opt)
		if err := playSecretMgr.Start(context.Background()); err != nil {
			log.Fatalf("播放防盗链已启用，但密钥初始化失败（请检查 Redis 配置与连通性）: %v", err)
		}
		playurl.Configure(playSecretMgr)
		pushEvery := secondsOr(cfg.PlaySign.ZMSPushIntervalSeconds, 60)
		go func() {
			ticker := time.NewTicker(pushEvery)
			defer ticker.Stop()
			for {
				pushPlaySecret(context.Background(), mediaSvc, mediaClient, playSecretMgr)
				<-ticker.C
			}
		}()
		log.Printf("播放地址防盗链已启用：TTL=%ds 轮换=%dh 推密钥周期=%s",
			cfg.PlaySign.TokenTTLSeconds, cfg.PlaySign.RotateHours, pushEvery)
	}

	var previewInviter previewapp.Inviter
	if sipMgr != nil {
		previewInviter = sipMgr
	}
	previewSvc := previewapp.NewService(channelRepo, deviceRepo, mediaRepo, previewInviter, mediaClient, onvifPreviewAdapter{svc: onvifSvc})
	// 预览看护器：周期巡检媒体流存活/关键帧，自愈断流并回收无人引用的会话。
	go previewSvc.Supervise(context.Background())

	// 设备侧（NVR 本地存储）录像查询/回放：按接入协议分发（GB28181 已接，ONVIF/插件为后续扩展）。
	playbackSvc := playbackapp.NewService(mediaRepo, mediaClient)
	playbackSvc.SetONVIFPlaybacker(onvifSvc) // ONVIF Profile G：设备侧录像检索/回放（经 ZMS 拉流代理）
	if sipMgr != nil {
		playbackSvc.SetGBPlaybacker(sipMgr)
		sipMgr.SetMediaStatusHandler(playbackSvc.HandleMediaStatus) // 回放结束（121）自动回收
	}

	// 录制：设备维度连续录制（复用预览取流 → ZCS 拉流落 PS）；看护器周期对齐任务与状态。
	recordSvc := recordapp.NewService(recordRepo, deviceRepo, channelRepo, mediaRepo,
		previewLiveAdapter{svc: previewSvc}, newStorageAdapter(storageclient.NewZCSClient()), mediaClient, playbackSvc)
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			recordSvc.Reconcile(context.Background())
			recordSvc.SettleStaleRecordings(context.Background())
		}
	}()
	// 对账补录：周期用 ZCS record/query 补齐漏收封口回调的已封口片段（webhook 单发失败即丢）。
	go func() {
		recordSvc.BackfillCloud(context.Background()) // 启动先补一次
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			recordSvc.BackfillCloud(context.Background())
		}
	}()

	// 媒体/存储节点心跳超时离线巡检。
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if n, err := mediaSvc.SweepOffline(mediaapp.NodeOfflineWindow); err != nil {
				log.Printf("节点离线巡检失败: %v", err)
			} else if n > 0 {
				log.Printf("节点离线巡检：%d 个节点心跳超时置离线", n)
			}
		}
	}()

	deviceSvc := deviceapp.NewService(deviceRepo)
	deviceSvc.SetGBAllocator(gbCodeAllocatorAdapter{cfg: gbConfigSvc, seq: gbCodeSeqRepo})
	deviceSvc.SetRecordCleaner(recordSvc)
	deviceHandler := handler.NewDeviceHandler(deviceSvc)
	channelHandler := handler.NewChannelHandler(channelapp.NewService(channelRepo))
	dictHandler := handler.NewDictHandler(dictapp.NewService(dictRepo))
	accessHandler := handler.NewAccessHandler(accessSvc)
	eventHandler := handler.NewEventHandler(eventSvc)
	eventHandler.SetClipPlayer(recordSvc)
	gbConfigHandler := handler.NewGBConfigHandler(gbConfigSvc)
	mediaHandler := handler.NewMediaHandler(mediaSvc)
	previewHandler := handler.NewPreviewHandler(previewSvc)
	recordHandler := handler.NewRecordHandler(recordSvc)
	catalogHandler := handler.NewCatalogHandler(catalogSvc)
	gbCodeHandler := handler.NewGBCodeHandler()
	infraSvc := infraapp.NewService(
		infraRepo, netprobe.New(), cfg,
		configfile.New(*cfgPath),
		persistence.NewPinger(db),
		redisprobe.New(cfg.Redis),
	)
	infraHandler := handler.NewInfraHandler(infraSvc)
	mapConfigHandler := handler.NewMapConfigHandler(mapcfgapp.NewService(mapConfigRepo))
	userHandler := handler.NewUserHandler(userapp.NewService(userRepo, roleRepo))
	roleHandler := handler.NewRoleHandler(roleapp.NewService(roleRepo, userRepo))
	accessTokenHandler := handler.NewAccessTokenHandler(accesstokenapp.NewService(accessTokenRepo))

	// 桌面客户端 API：统一目录 + 云台/预置位（GB 复用 access，ONVIF 经适配）。
	clientCatalogSvc := clientcatalogapp.NewService(catalogRepo, deviceRepo, channelRepo)
	controlSvc := controlapp.NewService(channelRepo, deviceRepo, accessSvc, onvifControlAdapter{svc: onvifSvc})
	clientHandler := handler.NewClientHandler(clientCatalogSvc, previewSvc, controlSvc, recordSvc)

	r := httpiface.NewRouter(authHandler, deviceHandler, channelHandler, dictHandler, accessHandler, eventHandler, gbConfigHandler, mediaHandler, previewHandler, recordHandler, infraHandler, catalogHandler, gbCodeHandler, mapConfigHandler, userHandler, roleHandler, accessTokenHandler, clientHandler, issuer)

	// 插件接入（切片 H）：受 plugaccess 编译开关门控，核心不含该源码时为空实现。
	registerPluginAccess(r, db, cfg, issuer, deviceSvc, accessSvc, previewSvc, eventSvc, playbackSvc, controlSvc)

	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	log.Printf("zws-web-base 启动于 %s", addr)
	if err := r.Run(addr); err != nil {
		log.Fatalf("服务启动失败: %v", err)
	}
}
