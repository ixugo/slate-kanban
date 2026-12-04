package conf

import (
	"context"
	"time"
)

type Bootstrap struct {
	ConfigVersion uint    // 配置文件版本
	Runtime       Runtime // 运行时
	Server        Server  // 服务器
	Data          Data    // 数据
	Log           Log     // 日志
}

type Runtime struct {
	Debug                bool                                `toml:"-" json:"-"`
	BuildVersion         string                              `toml:"-" json:"-"`
	ConfigDir            string                              `toml:"-" json:"-"`
	ConfigPath           string                              `toml:"-" json:"-"`
	Desktop              bool                                `toml:"-" json:"-"`
	InstallDesktopUpdate func(context.Context, string) error `toml:"-" json:"-"`
	OpenUpdateInstaller  func(context.Context, string) error `toml:"-" json:"-"`
	// RequestRestart 由 app.Run 在启动时填入：请求服务关闭后用 exe 指向的新程序重启；返回 false 表示当前环境不支持。
	RequestRestart func(exe string) bool `toml:"-" json:"-"`
}

type Server struct {
	HTTP ServerHTTP `comment:"对外提供的服务，建议由 nginx 代理"` // HTTP服务器
}

type ServerHTTP struct {
	Host     string      `comment:"监听地址，默认 0.0.0.0（所有 IPv4 网卡），端口默认 7070"`                        // 监听地址
	Port     int         `comment:"http 端口"`                                                      // 服务器端口号
	Timeout  Duration    `comment:"请求超时时间"`                                                       // 请求超时时间
	Passcode string      `comment:"可选访问口令；非空时 REST、MCP 与 /app 指标需要 Bearer 或登录后的会话 cookie，留空则免登录"` // 访问口令
	PProf    ServerPPROF // Pprof配置
}

// ServerPPROF 结构体，包含 Enabled 和 AccessIps 两个字段
type ServerPPROF struct {
	Enabled   bool     `comment:"是否启用 pprof, 建议设置为 true"`  // 是否启用
	AccessIps []string `comment:"访问白名单" json:"access_ips"` // 允许访问的IP地址列表
}

// Data 结构体，包含 Database 和 Redis 两个字段
type Data struct {
	// Database 数据库
	Database Database `comment:"Dsn 留空使用 ~/.slate-kanban/data.db；postgres:// 或 postgresql:// 开头走 PostgreSQL；SQLite 相对路径以程序所在目录为基准"`
	// ResourceDir 图片等资源文件的存放目录，数据库里只存相对它的路径
	ResourceDir string `comment:"图片等资源文件的存放目录，按项目分子目录；留空则用配置目录下的 resource"`
}

// Database 结构体，包含 Dsn、MaxIdleConns、MaxOpenConns、ConnMaxLifetime 和 SlowThreshold 五个字段
type Database struct {
	Dsn             string   // 数据源名称
	MaxIdleConns    int32    // 最大空闲连接数
	MaxOpenConns    int32    // 最大打开连接数
	ConnMaxLifetime Duration // 连接最大生命周期
	SlowThreshold   Duration // 慢查询阈值
}

// Log 结构体，包含 Dir、Level、MaxAge、RotationTime 和 RotationSize 五个字段
type Log struct {
	Name         string   `comment:"日志文件名(选填)"`
	Dir          string   `comment:"日志存储目录，不能使用特殊符号"`
	Level        string   `comment:"记录级别 debug/info/warn/error"`
	MaxAge       int      `comment:"保留日志多久，超过时间自动删除"`
	RotationTime Duration `comment:"多久时间，分割一个新的日志文件"`
	MaxSize      int      `comment:"多大文件，分割一个新的日志文件(MB)"`
	Compress     bool     `comment:"是否压缩日志"`
	MaxBackups   int      `comment:"保留的旧日志归档文件最大数量，超出的自动删除"`
}

type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	x, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(x)
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.Duration().String()), nil
}

func (d *Duration) Duration() time.Duration {
	return time.Duration(*d)
}
