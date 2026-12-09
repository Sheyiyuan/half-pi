package executor

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

// CatalogVersion 记录作用域内工具定义的修订和内容摘要。
type CatalogVersion struct {
	Revision uint64
	Digest   string
}

// ToolRegistrySnapshot 是工具定义在一个 revision 上的不可变规范视图。
type ToolRegistrySnapshot struct {
	Revision uint64
	Tools    []Tool
	Digest   string
}

// Catalog 是一组工具定义的独立注册表。
// 每个 Catalog 拥有自己的工具集合、单调 revision 和内容摘要，互不影响；
// 进程默认目录由 init() 自注册填充，派生目录用于按节点或作用域裁剪可见工具。
type Catalog struct {
	mu       sync.RWMutex
	tools    []Tool
	revision uint64
	digest   string
}

// NewCatalog 创建一个空的工具目录。
func NewCatalog() *Catalog {
	return &Catalog{}
}

// Register 注册一个工具；名称为空或与已有工具重名时返回错误。
// 注册时深拷贝工具定义，注册方之后修改原始 schema 不会影响目录。
func (c *Catalog) Register(tool Tool) error {
	if tool.Name == "" {
		return fmt.Errorf("executor: tool name cannot be empty")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.tools {
		if c.tools[i].Name == tool.Name {
			return fmt.Errorf("executor: duplicate tool registration: %s", tool.Name)
		}
	}
	c.tools = append(c.tools, cloneTool(tool))
	c.revision++
	c.digest = catalogDigest(c.tools)
	return nil
}

// MustRegister 注册一个工具，失败时 panic；供 init() 自注册使用。
func (c *Catalog) MustRegister(tool Tool) {
	if err := c.Register(tool); err != nil {
		panic(err.Error())
	}
}

// Find 按名称查找工具，返回深拷贝。
func (c *Catalog) Find(name string) (Tool, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.findLocked(name)
}

func (c *Catalog) findLocked(name string) (Tool, bool) {
	for i := range c.tools {
		if c.tools[i].Name == name {
			return cloneTool(c.tools[i]), true
		}
	}
	return Tool{}, false
}

func (c *Catalog) lookupVersion(name string) (Tool, bool, CatalogVersion) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	tool, found := c.findLocked(name)
	return tool, found, c.versionLocked()
}

// Version 返回当前目录版本，无需复制工具定义。
func (c *Catalog) Version() CatalogVersion {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.versionLocked()
}

func (c *Catalog) versionLocked() CatalogVersion {
	if c.digest == "" {
		return CatalogVersion{Digest: emptyCatalogDigest}
	}
	return CatalogVersion{Revision: c.revision, Digest: c.digest}
}

// Tools 返回目录中全部工具的深拷贝。
func (c *Catalog) Tools() []Tool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	tools := make([]Tool, len(c.tools))
	for i := range c.tools {
		tools[i] = cloneTool(c.tools[i])
	}
	return tools
}

// Snapshot 返回深拷贝工具定义、单调 revision 和规范摘要。
func (c *Catalog) Snapshot() ToolRegistrySnapshot {
	c.mu.RLock()
	tools := make([]Tool, len(c.tools))
	for i := range c.tools {
		tools[i] = cloneTool(c.tools[i])
	}
	version := c.versionLocked()
	c.mu.RUnlock()
	return ToolRegistrySnapshot{Revision: version.Revision, Tools: tools, Digest: version.Digest}
}

// Derive 返回一个新目录，只包含 keep 返回 true 的工具。
// keep 为 nil 时复制全部工具。派生目录与源目录完全独立。
func (c *Catalog) Derive(keep func(Tool) bool) *Catalog {
	derived := NewCatalog()
	for _, tool := range c.Tools() {
		if keep != nil && !keep(cloneTool(tool)) {
			continue
		}
		derived.tools = append(derived.tools, tool)
		derived.revision++
	}
	derived.digest = catalogDigest(derived.tools)
	return derived
}

var emptyCatalogDigest = catalogDigest(nil)

type toolContract struct {
	Name           string
	Description    string
	Parameters     map[string]any
	Annotations    ToolAnnotations
	DefaultConfirm bool
	OwnsConfirm    bool
	Check          bool
	PolicyCheck    bool
	DisplayVersion string
	Review         map[string]ReviewExposure  `json:",omitempty"`
	Display        map[string]DisplayExposure `json:",omitempty"`
	Internal       map[string]bool            `json:",omitempty"`
}

func describeToolContract(tool Tool) toolContract {
	contract := toolContract{
		Name: tool.Name, Description: tool.Description, Parameters: schemaParameters(tool.Parameters, true),
		Annotations: tool.Annotations, DefaultConfirm: tool.DefaultConfirm, OwnsConfirm: tool.OwnsConfirm,
		Check: tool.Check != nil, PolicyCheck: tool.PolicyCheck != nil,
		DisplayVersion: DisplayProjectionVersion,
		Review:         make(map[string]ReviewExposure), Display: make(map[string]DisplayExposure), Internal: make(map[string]bool),
	}
	contract.addPropertyPolicies(tool.Parameters, "")
	return contract
}

func (c *toolContract) addPropertyPolicies(schema *ObjectSchema, prefix string) {
	if schema == nil {
		return
	}
	for _, property := range schema.Properties {
		name := prefix + property.Name
		if property.Review != "" && property.Review != ReviewInclude {
			c.Review[name] = property.Review
		}
		if property.Display != "" && property.Display != DisplayShow {
			c.Display[name] = property.Display
		}
		if property.Internal {
			c.Internal[name] = true
		}
		c.addPropertyPolicies(property.Items, name+"[].")
	}
}

func toolContractDigest(tool Tool) string {
	encoded, _ := json.Marshal(describeToolContract(tool))
	return hashDigest(encoded)
}

func catalogDigest(tools []Tool) string {
	digestTools := make([]toolContract, len(tools))
	for i := range tools {
		digestTools[i] = describeToolContract(tools[i])
	}
	sort.Slice(digestTools, func(i, j int) bool { return digestTools[i].Name < digestTools[j].Name })
	encoded, _ := json.Marshal(digestTools)
	digest := sha256.Sum256(append([]byte("half-pi:tool-registry:v2\x00"), encoded...))
	return fmt.Sprintf("sha256:%x", digest[:])
}

func cloneTool(tool Tool) Tool {
	tool.Parameters = cloneObjectSchema(tool.Parameters)
	return tool
}

func cloneObjectSchema(schema *ObjectSchema) *ObjectSchema {
	if schema == nil {
		return nil
	}
	cloned := *schema
	cloned.Properties = append([]PropertySchema(nil), schema.Properties...)
	cloned.Required = append([]string(nil), schema.Required...)
	for i := range cloned.Properties {
		cloned.Properties[i].Items = cloneObjectSchema(cloned.Properties[i].Items)
	}
	return &cloned
}

// ── 进程默认目录 ──

var defaultCatalog = NewCatalog()

// DefaultCatalog 返回由 init() 自注册填充的进程默认工具目录。
func DefaultCatalog() *Catalog { return defaultCatalog }

// Register 在 init() 中调用，注册工具到进程默认目录。
func Register(t Tool) { defaultCatalog.MustRegister(t) }

// RegisteredTools 返回进程默认目录中的所有工具。
func RegisteredTools() []Tool { return defaultCatalog.Tools() }

// RegisteredToolsSnapshot 返回进程默认目录的深拷贝、revision 和摘要。
func RegisteredToolsSnapshot() ToolRegistrySnapshot { return defaultCatalog.Snapshot() }

// FindTool 按名称在进程默认目录中查找工具。
func FindTool(name string) (Tool, bool) { return defaultCatalog.Find(name) }
