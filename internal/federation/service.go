package federation

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Cipher 加解密外部凭据（refresh token、访问令牌、client_secret、PKCE verifier）。
// 由 cmd/zeokeel 以 crypto.Keyring 与平台 DEK 适配实现（规格第 4.4 节）。
type Cipher interface {
	Encrypt(plaintext []byte) (string, error)
	Decrypt(ciphertext string) ([]byte, error)
}

// Deps 是 Service 的依赖。
type Deps struct {
	DB     store.Beginner // zeokeel_runtime 连接池
	HTTP   HTTPDoer       // *outbound.Client
	Cipher Cipher
	// PublicURL 是 server.public_url；外部授权回调为 <PublicURL>/federation/callback（前端路由）。
	PublicURL string
	Now       func() time.Time
	NewID     func() uuid.UUID
	// OnChange 在外部能力集变化的事务提交后调用（本实例立即重建平台能力集；其他实例经 NOTIFY cache_invalidate）。可空。
	OnChange func()
	Logger   *slog.Logger
}

// Service 实现外部服务管理能力、外部工具能力与流程 call: mcp。
type Service struct {
	d Deps

	mu      sync.RWMutex
	invoker contract.Invoker

	// stdio 是命令型连接的宿主与会话（ADR-414、416）。
	stdio stdioState
}

// New 创建 Service。
func New(d Deps) (*Service, error) {
	if d.DB == nil || d.HTTP == nil || d.Cipher == nil {
		return nil, errors.New("federation: DB、HTTP、Cipher 必填")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewID == nil {
		d.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	d.PublicURL = strings.TrimSuffix(d.PublicURL, "/")
	return &Service{d: d}, nil
}

// SetInvoker 注入注册表（CallMCP 经它走完整调用管道）。registry 在收集 Specs 之后才能构建，因此用 setter。
func (s *Service) SetInvoker(inv contract.Invoker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invoker = inv
}

func (s *Service) getInvoker() contract.Invoker {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.invoker
}

// redirectURI 是外部授权回调地址。
func (s *Service) redirectURI() string { return s.d.PublicURL + "/federation/callback" }

func (s *Service) changed() {
	if s.d.OnChange != nil {
		s.d.OnChange()
	}
}
