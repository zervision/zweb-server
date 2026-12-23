package config

import (
	"net"
	"strconv"

	"github.com/spf13/viper"
)

// Config 应用配置（对应 configs/config.yaml）。
type Config struct {
	Server   ServerConfig   `mapstructure:"server"`
	MySQL    MySQLConfig    `mapstructure:"mysql"`
	Redis    RedisConfig    `mapstructure:"redis"`
	JWT      JWTConfig      `mapstructure:"jwt"`
	Agent    AgentConfig    `mapstructure:"agent"`
	PlaySign PlaySignConfig `mapstructure:"play_sign"`
	GB28181  GB28181Config  `mapstructure:"gb28181"`
}

// GB28181Config 平台侧国标 SIP 默认参数（对应 zws_gb_sip_config 初始值）。
// 数据库已有配置时以数据库为准；仅在首次启动（库中无记录）时用它初始化。
type GB28181Config struct {
	Enable             bool   `mapstructure:"enable"`
	IP                 string `mapstructure:"ip"`
	Port               int    `mapstructure:"port"`
	Domain             string `mapstructure:"domain"`
	DeviceID           string `mapstructure:"device_id"`
	Password           string `mapstructure:"password"`
	Transport          string `mapstructure:"transport"`
	StreamMode         string `mapstructure:"stream_mode"`
	Alarm              bool   `mapstructure:"alarm"`
	RequirePreRegister bool   `mapstructure:"require_pre_register"`
	AutoMountCatalog   bool   `mapstructure:"auto_mount_catalog"`
	CatalogWithRegion  bool   `mapstructure:"catalog_with_region"`
}

// PlaySignConfig 播放地址防盗链签名配置（只作用于“下发的播放 URL 签名”，
// 与控制面接口、流媒体引擎本身无关；流媒体侧验签由 zmedia-fusion 的 [auth] 开关控制）。
//
//	enable                 总开关。false=下发裸地址（旧行为）；true=地址追加 token/exp。
//	                       true 时须同时打开 zmedia-fusion 的 [auth].enable。
//	token_ttl_seconds      令牌有效期（秒）。断链后原地址最多还能用这么久。
//	secret_redis_key       共享密钥在 Redis 的键名；密钥值由本服务首次启动随机生成并写入，
//	                       无需人工设置（详见《仓库映射与发布规则.md》§8）。
//	rotate_hours           密钥自动轮换周期（小时）；0=不轮换。
//	grace_seconds          轮换宽限（秒）：宽限内新旧两把密钥都接受，须 ≥ token_ttl_seconds。
//	zms_push_interval_seconds  向在线流媒体节点重发密钥的周期（秒）；用于节点重启后补发。
type PlaySignConfig struct {
	Enable                 bool   `mapstructure:"enable"`
	TokenTTLSeconds        int    `mapstructure:"token_ttl_seconds"`
	SecretRedisKey         string `mapstructure:"secret_redis_key"`
	RotateHours            int    `mapstructure:"rotate_hours"`
	GraceSeconds           int    `mapstructure:"grace_seconds"`
	ZMSPushIntervalSeconds int    `mapstructure:"zms_push_interval_seconds"`
}

type ServerConfig struct {
	Port int    `mapstructure:"port"`
	Mode string `mapstructure:"mode"`
	// PublicURL 对外访问基地址（如 https://cam.example.com 或 http://1.2.3.4）。
	// 非空时播放地址按它拼（http/https/wss + 默认端口），不再写死媒体节点 IP:端口。
	PublicURL string `mapstructure:"public_url"`
}

// AgentConfig 是本地协议宿主（zws-agent）的托管配置。
//   - mode=local（默认）：zws-server 启动时自动拉起并守护 zws-agent；
//   - mode=remote：agent 由外部单独部署，server 不派生进程；
//   - mode=off：不启用 agent。
type AgentConfig struct {
	Mode   string   `mapstructure:"mode"`
	Exe    string   `mapstructure:"exe"`
	Config string   `mapstructure:"config"`
	Token  string   `mapstructure:"token"` // 接入口令：优先取此配置，为空回退 ZWS_AGENT_TOKEN 环境变量
	Args   []string `mapstructure:"args"`
}

// MySQLConfig 数据库连接参数。字符集固定 utf8mb4（不开放配置）。
type MySQLConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
	Database string `mapstructure:"database"`
}

// RedisConfig Redis 连接参数（单库，db 固定 0）。
type RedisConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Password string `mapstructure:"password"`
}

// Addr 返回 Redis 连接地址；未配置时为空。
func (c RedisConfig) Addr() string {
	if c.Host == "" || c.Port <= 0 {
		return ""
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

type JWTConfig struct {
	Secret      string `mapstructure:"secret"`
	ExpireHours int    `mapstructure:"expire_hours"`
}

// Load 从指定路径加载配置（yaml）。缺省项由 SetDefault 补齐，保证
// 最小配置（只填必改项）即可启动，默认值见 zdesign/03-端口与配置规范.md。
func Load(path string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	applyDefaults(v)
	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// applyDefaults 铺默认值：文件未写的键使用以下默认值。
func applyDefaults(v *viper.Viper) {
	v.SetDefault("server.port", 80)
	v.SetDefault("server.mode", "release")

	v.SetDefault("mysql.host", "127.0.0.1")
	v.SetDefault("mysql.port", 3306)
	v.SetDefault("mysql.user", "root")
	v.SetDefault("mysql.database", "zws_base")

	v.SetDefault("redis.host", "127.0.0.1")
	v.SetDefault("redis.port", 6379)

	v.SetDefault("jwt.expire_hours", 24)

	v.SetDefault("play_sign.token_ttl_seconds", 300)
	v.SetDefault("play_sign.secret_redis_key", "zws:media:play_secret")
	v.SetDefault("play_sign.rotate_hours", 24)
	v.SetDefault("play_sign.grace_seconds", 600)
	v.SetDefault("play_sign.zms_push_interval_seconds", 60)

	v.SetDefault("agent.mode", "local")
	v.SetDefault("agent.exe", "bin/agent/zws-agent")
	v.SetDefault("agent.config", "configs/agent.yaml")

	v.SetDefault("gb28181.enable", true)
	v.SetDefault("gb28181.port", 5060)
	v.SetDefault("gb28181.domain", "3402000000")
	v.SetDefault("gb28181.transport", "udp")
	v.SetDefault("gb28181.stream_mode", "udp")
}
