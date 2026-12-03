package economy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/bangbang/server-go/internal/gamedata"
)

// ShopTab mirrors one tab entry inside normal_shop_catalog.json.
type ShopTab struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

// ShopPayment describes one payment option for a ShopOffer.
type ShopPayment struct {
	Key      string `json:"key"`
	CoinType int    `json:"coinType"`
	Price    int    `json:"price"`
	Quantity int    `json:"quantity"`
}

// ShopIcon holds static asset icon metadata for public_catalog().
type ShopIcon struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	SHA256 string `json:"sha256"`
}

// ShopOffer defines one item or tank offer inside normal_shop_catalog.json.
type ShopOffer struct {
	GoodsID       int           `json:"goodsId"`
	ItemID        int           `json:"itemId"`
	Tab           int           `json:"tab"`
	GrantKind     string        `json:"grantKind"`
	Name          string        `json:"name"`
	Description   string        `json:"description,omitempty"`
	Icon          *ShopIcon     `json:"icon,omitempty"`
	ContainerType int           `json:"containerType,omitempty"`
	MaxCount      int           `json:"maxCount"`
	Payments      []ShopPayment `json:"payments"`
	CanUseGift    bool          `json:"canUseGift,omitempty"`
	AutoUse       bool          `json:"autoUse,omitempty"`
	Available     bool          `json:"available"`
}

// BoxRewardGrant describes a single reward inside a box branch.
type BoxRewardGrant struct {
	Kind        string `json:"kind"`
	ID          any    `json:"id"` // int for tank/item, string ("cash"/"golden"/"gift") for currency
	Quantity    int    `json:"quantity"`
	SkipIfOwned bool   `json:"skip_if_owned,omitempty"`
}

// ShopBox describes a fixed or random box/egg inside normal_shop_catalog.json or ItemTemplate_table.xml.
type ShopBox struct {
	ItemID             int              `json:"itemId"`
	Name               string           `json:"name"`
	Mode               string           `json:"mode"`
	MainPercent        int              `json:"main_percent,omitempty"`
	ShardPercent       int              `json:"shard_percent,omitempty"`
	MaterialPercent    int              `json:"material_percent,omitempty"`
	DuplicatePolicy    string           `json:"duplicate_policy,omitempty"`
	AllowSameContainer bool             `json:"allow_same_container,omitempty"`
	MainRewards        []BoxRewardGrant `json:"main_rewards,omitempty"`
	ShardRewards       []BoxRewardGrant `json:"shard_rewards,omitempty"`
	MaterialRewards    []BoxRewardGrant `json:"material_rewards,omitempty"`
	FixedRewards       []BoxRewardGrant `json:"fixed_rewards,omitempty"`
}

// RewardDescriptor describes an item, tank, or currency award target.
type RewardDescriptor struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	ID          any    `json:"id"`
	Category    string `json:"category"`
	Name        string `json:"name"`
	MaxQuantity int    `json:"max_quantity"`
	Unique      bool   `json:"unique"`
	Level       int    `json:"level,omitempty"`
	Container   int    `json:"container,omitempty"`
	StackMax    int    `json:"stack_max,omitempty"`
	Note        string `json:"note,omitempty"`
}

// NormalShopCatalog represents the validated server normal_shop_catalog.json.
type NormalShopCatalog struct {
	V        int                         `json:"v"`
	Revision string                      `json:"revision"`
	Tabs     []ShopTab                   `json:"tabs"`
	Offers   []ShopOffer                 `json:"offers"`
	Boxes    map[string]ShopBox          `json:"boxes"`
	Rewards  map[string]RewardDescriptor `json:"rewards"`
}

// LoadNormalShopCatalog parses and verifies catalog.NormalShopCatalog().
func LoadNormalShopCatalog(cat *gamedata.Catalog) (*NormalShopCatalog, error) {
	if cat == nil {
		return nil, errors.New("gamedata catalog is nil")
	}
	raw := cat.NormalShopCatalog()
	if len(raw) == 0 {
		return nil, errors.New("normal_shop_catalog.json not loaded")
	}
	var parsed NormalShopCatalog
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse normal_shop_catalog: %w", err)
	}
	return &parsed, nil
}

func (c *NormalShopCatalog) boxPayload(box ShopBox) map[string]any {
	b := map[string]any{
		"itemId": box.ItemID,
		"name":   box.Name,
		"mode":   box.Mode,
	}
	if box.MainPercent != 0 {
		b["main_percent"] = box.MainPercent
	}
	if box.ShardPercent != 0 {
		b["shard_percent"] = box.ShardPercent
	}
	if box.MaterialPercent != 0 {
		b["material_percent"] = box.MaterialPercent
	}
	if box.DuplicatePolicy != "" {
		b["duplicate_policy"] = box.DuplicatePolicy
	}
	if len(box.MainRewards) > 0 {
		b["main_rewards"] = c.describeGrants(box.MainRewards)
	}
	if len(box.ShardRewards) > 0 {
		b["shard_rewards"] = c.describeGrants(box.ShardRewards)
	}
	if len(box.MaterialRewards) > 0 {
		b["material_rewards"] = c.describeGrants(box.MaterialRewards)
	}
	if len(box.FixedRewards) > 0 {
		b["fixed_rewards"] = c.describeGrants(box.FixedRewards)
	}
	return b
}

// PublicCatalogPayload builds the JSON payload served by /capi/normalshopquery.php
// matching Python's normal_shop.public_catalog().
func (c *NormalShopCatalog) PublicCatalogPayload() map[string]any {
	boxesOut := make(map[string]any, len(c.Boxes))
	for key, box := range c.Boxes {
		boxesOut[key] = c.boxPayload(box)
	}
	return map[string]any{
		"v":        c.V,
		"revision": c.Revision,
		"tabs":     c.Tabs,
		"offers":   c.Offers,
		"boxes":    boxesOut,
	}
}

func (c *NormalShopCatalog) describeGrants(grants []BoxRewardGrant) []map[string]any {
	return c.describeGrantsWithGD(grants, nil)
}

func (c *NormalShopCatalog) describeGrantsWithGD(grants []BoxRewardGrant, gd *gamedata.Catalog) []map[string]any {
	out := make([]map[string]any, 0, len(grants))
	for _, g := range grants {
		desc := resolveRewardDesc(c, gd, g.Kind, g.ID)
		ident := g.ID
		if g.Kind == "currency" {
			if s, ok := g.ID.(string); ok {
				if ct := CurrencyToCoinType(s); ct > 0 {
					ident = ct
				}
			}
		} else {
			if n, ok := grantIDInt(g.ID); ok {
				ident = n
			}
		}
		entry := map[string]any{
			"kind":     g.Kind,
			"id":       ident,
			"name":     desc.Name,
			"quantity": g.Quantity,
			"category": desc.Category,
		}
		if desc.Container > 0 {
			entry["container"] = desc.Container
		}
		out = append(out, entry)
	}
	return out
}

func resolveRewardDesc(c *NormalShopCatalog, gd *gamedata.Catalog, kind string, id any) RewardDescriptor {
	var desc RewardDescriptor
	if c != nil && c.Rewards != nil {
		desc = c.Rewards[rewardKey(kind, id)]
	}
	if kind == "item" && gd != nil {
		iid, ok := grantIDInt(id)
		if ok && iid > 0 {
			if row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(iid)}); err == nil {
				if desc.Name == "" {
					desc.Name = row["szName"]
				}
				if desc.Container <= 0 {
					if cn, err := strconv.Atoi(row["nContType"]); err == nil {
						desc.Container = cn
					}
				}
				if desc.StackMax <= 0 {
					if sm, err := strconv.Atoi(row["iStackMax"]); err == nil && sm > 0 {
						desc.StackMax = sm
					}
				}
				if desc.Category == "" {
					switch desc.Container {
					case 4:
						desc.Category = "avatar"
						desc.Unique = true
					case 5:
						desc.Category = "helper"
					case 6:
						desc.Category = "skin"
						desc.Unique = true
					case 7:
						desc.Category = "background"
						desc.Unique = true
					case 9:
						desc.Category = "halo"
						desc.Unique = true
					case 10:
						desc.Category = "crystal"
					default:
						desc.Category = "material"
					}
				}
			}
		}
	} else if kind == "tank" && gd != nil {
		tid, ok := grantIDInt(id)
		if ok && tid > 0 {
			if desc.Name == "" {
				desc.Name = fmt.Sprintf("Tank %d", tid)
			}
			desc.Unique = true
			if desc.Level <= 0 {
				desc.Level = 1
			}
			if desc.Category == "" {
				desc.Category = "tank"
			}
		}
	} else if kind == "currency" {
		if col, err := CatalogCurrencyToColumn(fmt.Sprint(id)); err == nil {
			if desc.Name == "" {
				desc.Name = CurrencyLabel(col)
			}
			if desc.Category == "" {
				desc.Category = "currency"
			}
		}
	}
	return desc
}

// requiredHammerForBox returns the hammer item template ID and name if templateID's
// ItemTemplate iReuseB points to an nType=34 hammer item.
func requiredHammerForBox(gd *gamedata.Catalog, templateID int) (int, string, bool) {
	if gd == nil || templateID <= 0 {
		return 0, "", false
	}
	row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(templateID)})
	if err != nil {
		return 0, "", false
	}
	hID, err := strconv.Atoi(strings.TrimSpace(row["iReuseB"]))
	if err != nil || hID <= 0 {
		return 0, "", false
	}
	hRow, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(hID)})
	if err != nil || hRow["nType"] != "34" {
		return 0, "", false
	}
	name := hRow["szName"]
	if name == "" {
		name = fmt.Sprintf("Vật phẩm #%d", hID)
	}
	return hID, name, true
}

// resolveShopBox resolves a box/egg configuration, preferring nType=69 tank eggs
// and ItemPresentTemplate_table.xml, then normal_shop_catalog.json boxes, and
// falling back to nType=27 tank eggs and special ItemTemplate_table.xml boxes/packs.
func resolveShopBox(shopCat *NormalShopCatalog, gd *gamedata.Catalog, templateID int) (ShopBox, bool) {
	if box, ok := resolveTankEggBox(gd, templateID, true); ok {
		return box, true
	}
	if box, ok := resolveItemPresentBox(gd, templateID); ok {
		return box, true
	}
	if shopCat != nil {
		if box, ok := shopCat.Boxes[strconv.Itoa(templateID)]; ok {
			return box, true
		}
	}
	if box, ok := resolveTankEggBox(gd, templateID, false); ok {
		return box, true
	}
	if box, ok := resolveSpecialItemBox(gd, templateID); ok {
		return box, true
	}
	return ShopBox{}, false
}

var defaultEggMaterials = []BoxRewardGrant{
	{Kind: "currency", ID: "golden", Quantity: 10000},
	{Kind: "item", ID: 3000051, Quantity: 50},
	{Kind: "item", ID: 3000001, Quantity: 50},
	{Kind: "item", ID: 3000147, Quantity: 5},
	{Kind: "item", ID: 3000148, Quantity: 5},
}

func randomTankBox(templateID int, name string, tankIDs ...int) ShopBox {
	grants := make([]BoxRewardGrant, 0, len(tankIDs))
	for _, tid := range tankIDs {
		grants = append(grants, BoxRewardGrant{Kind: "tank", ID: tid, Quantity: 1})
	}
	return ShopBox{
		ItemID:             templateID,
		Name:               name,
		Mode:               "random",
		MainPercent:        100,
		AllowSameContainer: true,
		MainRewards:        grants,
	}
}

func randomItemBox(templateID int, name string, allowSame bool, itemIDs ...int) ShopBox {
	grants := make([]BoxRewardGrant, 0, len(itemIDs))
	for _, iid := range itemIDs {
		grants = append(grants, BoxRewardGrant{Kind: "item", ID: iid, Quantity: 1})
	}
	return ShopBox{
		ItemID:             templateID,
		Name:               name,
		Mode:               "random",
		MaterialPercent:    100,
		AllowSameContainer: allowSame,
		MaterialRewards:    grants,
	}
}

func fixedBox(templateID int, name string, allowSame bool, grants ...BoxRewardGrant) ShopBox {
	return ShopBox{
		ItemID:             templateID,
		Name:               name,
		Mode:               "fixed",
		AllowSameContainer: allowSame,
		FixedRewards:       grants,
	}
}

var staticSpecialBoxes = map[int]ShopBox{
	3000153: { // Đá Bright
		ItemID:          3000153,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 1}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000147, Quantity: 1}},
	},
	3000152: randomItemBox(3000152, "Vật liệu thường lv1", false, 3000001, 3000011, 3000102, 3000111),
	3000157: { // 月华水晶 (hammer 3000156)
		ItemID:          3000157,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000147, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000147, Quantity: 1}},
	},
	3000158: { // 日耀水晶 (hammer 3000156)
		ItemID:          3000158,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 1}},
	},
	3000160: { // 日耀水晶(VN) (hammer 3000156)
		ItemID:          3000160,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 1}},
	},
	2004155: { // KNB Tài Thần (Roulette)
		ItemID:          2004155,
		Mode:            "random",
		MainPercent:     10,
		MaterialPercent: 90,
		MainRewards: []BoxRewardGrant{
			{Kind: "currency", ID: "golden", Quantity: 888888},
			{Kind: "currency", ID: "gift", Quantity: 888},
		},
		MaterialRewards: []BoxRewardGrant{
			{Kind: "currency", ID: "golden", Quantity: 88888},
		},
	},
	2001512: randomTankBox(2001512, "Quà Tank Ngẫu Nhiên", 10000065, 10000078, 10000054, 10000042),
	2001521: randomTankBox(2001521, "Quà Tank Quý", 10000051, 10000082, 10000077, 10000032),
	2003042: randomTankBox(2003042, "Trứng Tank Ngẫu Nhiên", 10000031, 10000037, 10000033, 10000030, 10000032, 10000034, 10000036, 10000038, 10000040, 10000039, 10000041, 10000042, 10000045),
	2003108: randomTankBox(2003108, "Gói Tank Ngẫu Nhiên Tháng 4", 10000038, 10000039, 10000040, 10000041, 10000042, 10000045, 10000046, 10000047, 10000048, 10000049, 10000050, 10000053, 10000055),
	2003152: randomTankBox(2003152, "Rương Siêu Tank", 10000055, 10000059, 10000062, 10000064, 10000065, 10000069, 10000070, 10000071, 10000074),
	2009417: randomTankBox(2009417, "Thẻ Tank Ngẫu Nhiên - 1", 10000051, 10000056, 10000060, 10000061, 10000091, 10000092, 10000093, 10000094),
	2009418: randomTankBox(2009418, "Thẻ Tank Ngẫu Nhiên - 2", 10000073, 10000076, 10000078, 10000082, 10000085, 10000095, 10000096, 10000080),
	2009436: randomTankBox(2009436, "Thẻ tank ngẫu nhiên - 3", 10000061, 10000078, 10000082, 10000087, 10000097, 10000099, 10000102, 10000101),
	2009437: randomTankBox(2009437, "Thẻ tank ngẫu nhiên - 4", 10000051, 10000056, 10000060, 10000083, 10000098, 10000100, 10000103, 10000104),
	2009444: randomTankBox(2009444, "Thẻ tank ngẫu nhiên - 5", 10000077, 10000086, 10000090, 10000093, 10000107, 10000106, 10000109, 10000111),
	2009445: randomTankBox(2009445, "Thẻ tank ngẫu nhiên - 6", 10000088, 10000089, 10000091, 10000095, 10000105, 10000108, 10000110, 10000112),
	2600075: randomItemBox(2600075, "Box Movie", true, 2003050, 2003040, 2003071, 2003084, 2003097),
	2600076: randomItemBox(2600076, "Box legend character", true, 2003056, 2003057, 2003063, 2003064, 2003091),
	2600077: randomItemBox(2600077, "Box Fairy tank", true, 2003063, 2003057, 2003064, 2003061, 2003079),
	2600078: randomItemBox(2600078, "Box Animal", true, 2003055, 2003056, 2003057, 2003069, 2003086),
	2600079: randomItemBox(2600079, "Box Sword Man", true, 2003058, 2003070, 2003064, 2003077, 2003081),
	2600080: randomItemBox(2600080, "Box legend fighter", true, 2003040, 2003071, 2003064, 2003053, 2003067, 2003075),
	2600081: randomItemBox(2600081, "Box fighter", true, 2003046, 2003040, 2003071, 2003064, 2003082),
	2600082: randomItemBox(2600082, "Box Manga", true, 2003046, 2003054, 2003076, 2003078, 2003080),
	2003001: randomItemBox(2003001, "Trứng Cơ Khí Nhỏ", false, 3000001, 3000011, 3000102, 3000111),
	2003002: randomItemBox(2003002, "Trứng Phục Sinh Nhỏ", false, 3000051, 3000052, 3000053, 3000054, 3000055),
	2003003: randomItemBox(2003003, "Trứng Manga Nhỏ", false, 3000147, 3000051, 3000001, 3800001),
	2003004: { // Trứng Manga (Roulette)
		ItemID:          2003004,
		Mode:            "random",
		MainPercent:     25,
		MaterialPercent: 75,
		MainRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3000148, Quantity: 2},
			{Kind: "item", ID: 3800002, Quantity: 1},
			{Kind: "item", ID: 3900002, Quantity: 1},
			{Kind: "item", ID: 4400002, Quantity: 1},
		},
		MaterialRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3000147, Quantity: 2},
			{Kind: "item", ID: 3800001, Quantity: 2},
			{Kind: "item", ID: 3900001, Quantity: 2},
			{Kind: "item", ID: 4400001, Quantity: 2},
		},
	},
	2003005: {
		ItemID:          2003005,
		Mode:            "random",
		MaterialPercent: 100,
		MaterialRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3000051, Quantity: 5},
			{Kind: "item", ID: 3000052, Quantity: 5},
			{Kind: "item", ID: 3000053, Quantity: 5},
			{Kind: "item", ID: 3000054, Quantity: 5},
			{Kind: "item", ID: 3000055, Quantity: 5},
		},
	},
	2003006: {
		ItemID:          2003006,
		Mode:            "random",
		MaterialPercent: 100,
		MaterialRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3000147, Quantity: 3},
			{Kind: "item", ID: 3000148, Quantity: 2},
			{Kind: "item", ID: 3800001, Quantity: 2},
			{Kind: "item", ID: 3800002, Quantity: 1},
		},
	},
	2003007: {
		ItemID:          2003007,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 3}, {Kind: "item", ID: 3800002, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000001, Quantity: 30}, {Kind: "item", ID: 3000051, Quantity: 20}, {Kind: "item", ID: 3000147, Quantity: 2}},
	},
	2003008: {
		ItemID:          2003008,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 3}, {Kind: "item", ID: 3800002, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000052, Quantity: 20}, {Kind: "item", ID: 3000102, Quantity: 30}, {Kind: "item", ID: 3000147, Quantity: 2}},
	},
	2003009: {
		ItemID:          2003009,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3000148, Quantity: 3}, {Kind: "item", ID: 3800002, Quantity: 2}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3000053, Quantity: 20}, {Kind: "item", ID: 3000111, Quantity: 30}, {Kind: "item", ID: 3000147, Quantity: 2}},
	},
	2003130: { // 西瓜
		ItemID:             2003130,
		Mode:               "random",
		MainPercent:        20,
		MaterialPercent:    80,
		AllowSameContainer: true,
		MainRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3800002, Quantity: 1},
			{Kind: "item", ID: 2003017, Quantity: 1},
		},
		MaterialRewards: []BoxRewardGrant{
			{Kind: "item", ID: 3000001, Quantity: 30},
			{Kind: "item", ID: 3000052, Quantity: 20},
			{Kind: "item", ID: 3000148, Quantity: 1},
			{Kind: "item", ID: 2600004, Quantity: 2},
		},
	},
	2004010: { // 喜糖
		ItemID:          2004010,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "currency", ID: "gift", Quantity: 88}},
		MaterialRewards: []BoxRewardGrant{{Kind: "currency", ID: "golden", Quantity: 10000}, {Kind: "item", ID: 3000051, Quantity: 10}, {Kind: "item", ID: 3000147, Quantity: 1}},
	},
	2004185: { // 神秘宝箱
		ItemID:             2004185,
		Mode:               "random",
		MainPercent:        10,
		MaterialPercent:    90,
		AllowSameContainer: true,
		MainRewards:        []BoxRewardGrant{{Kind: "currency", ID: "gift", Quantity: 8888}, {Kind: "item", ID: 2003056, Quantity: 1}},
		MaterialRewards:    []BoxRewardGrant{{Kind: "item", ID: 3000051, Quantity: 20}, {Kind: "item", ID: 3000001, Quantity: 20}, {Kind: "item", ID: 3000148, Quantity: 2}},
	},
	2004186: { // 助手礼包
		ItemID:          2004186,
		Mode:            "random",
		MainPercent:     20,
		MaterialPercent: 80,
		MainRewards:     []BoxRewardGrant{{Kind: "item", ID: 3800002, Quantity: 1}, {Kind: "item", ID: 3900002, Quantity: 1}, {Kind: "item", ID: 4400002, Quantity: 1}},
		MaterialRewards: []BoxRewardGrant{{Kind: "item", ID: 3800001, Quantity: 1}, {Kind: "item", ID: 3900001, Quantity: 1}, {Kind: "item", ID: 4400001, Quantity: 1}},
	},
	2009435: { // 坦克蛋宝箱
		ItemID:             2009435,
		Mode:               "random",
		MainPercent:        20,
		MaterialPercent:    80,
		AllowSameContainer: true,
		MainRewards:        []BoxRewardGrant{{Kind: "currency", ID: "gift", Quantity: 100}, {Kind: "item", ID: 2009021, Quantity: 1}},
		MaterialRewards:    []BoxRewardGrant{{Kind: "item", ID: 3000001, Quantity: 20}, {Kind: "item", ID: 3000052, Quantity: 20}, {Kind: "item", ID: 3000148, Quantity: 2}},
	},
	2600037: { // 欢乐时光礼盒
		ItemID:             2600037,
		Mode:               "random",
		MainPercent:        10,
		MaterialPercent:    90,
		AllowSameContainer: true,
		MainRewards:        []BoxRewardGrant{{Kind: "tank", ID: 10000056, Quantity: 1}, {Kind: "currency", ID: "gift", Quantity: 888}},
		MaterialRewards:    []BoxRewardGrant{{Kind: "item", ID: 3000111, Quantity: 20}, {Kind: "item", ID: 3000102, Quantity: 20}, {Kind: "item", ID: 2003017, Quantity: 1}},
	},
	2000001: fixedBox(2000001, "晶石卡", false, BoxRewardGrant{Kind: "currency", ID: "crystal", Quantity: 1000}),
	2002169: fixedBox(2002169, "4399点券", false, BoxRewardGrant{Kind: "currency", ID: "cash", Quantity: 4399}),
	2009044: fixedBox(2009044, "300点券", false, BoxRewardGrant{Kind: "currency", ID: "cash", Quantity: 300}),
	2004274: fixedBox(2004274, "圣诞每日礼包", true,
		BoxRewardGrant{Kind: "currency", ID: "cash", Quantity: 50},
		BoxRewardGrant{Kind: "item", ID: 2003017, Quantity: 2},
		BoxRewardGrant{Kind: "item", ID: 3000111, Quantity: 50},
		BoxRewardGrant{Kind: "item", ID: 3000102, Quantity: 50},
	),
}

func resolveSpecialItemBox(gd *gamedata.Catalog, templateID int) (ShopBox, bool) {
	if gd == nil || templateID <= 0 {
		return ShopBox{}, false
	}
	row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(templateID)})
	if err != nil {
		return ShopBox{}, false
	}
	name := row["szName"]
	if box, ok := staticSpecialBoxes[templateID]; ok {
		if name != "" {
			box.Name = name
		}
		return box, true
	}

	// Random shard pack (2003113): Minion, Baymax, Hades, Optimus Prime, Tiên Cá.
	if templateID == 2003113 {
		shardTanks := []int{10000060, 10000073, 10000092, 10000062, 10000065}
		var grants []BoxRewardGrant
		for _, tid := range shardTanks {
			if sid, _, ok := gd.FindTankShardItem(tid); ok {
				grants = append(grants, BoxRewardGrant{Kind: "item", ID: sid, Quantity: 1})
			}
		}
		if len(grants) > 0 {
			return ShopBox{ItemID: templateID, Name: name, Mode: "random", MaterialPercent: 100, MaterialRewards: grants}, true
		}
	}

	// Level-up gift packs (2000201..2000208) & recharge packs (2001206, 2001208, 2001209).
	if row["nType"] == "20" {
		if templateID >= 2000201 && templateID <= 2000208 {
			tier := templateID - 2000200
			return fixedBox(templateID, name, false,
				BoxRewardGrant{Kind: "currency", ID: "golden", Quantity: 5000 * tier},
				BoxRewardGrant{Kind: "item", ID: 3000001, Quantity: 10 * tier},
				BoxRewardGrant{Kind: "item", ID: 3000051, Quantity: 10 * tier},
			), true
		}
		if templateID == 2001206 || templateID == 2001208 || templateID == 2001209 {
			return fixedBox(templateID, name, false,
				BoxRewardGrant{Kind: "currency", ID: "golden", Quantity: 50000},
				BoxRewardGrant{Kind: "item", ID: 3000148, Quantity: 5},
				BoxRewardGrant{Kind: "item", ID: 3000147, Quantity: 10},
			), true
		}
	}

	if row["nType"] != "27" {
		return ShopBox{}, false
	}

	// Level-6 tank exclusive materials smashable with Búa Vạn Năng (iReuseB == 3000156).
	if row["iReuseB"] == "3000156" && (row["iReuseA"] == "10000" || row["iReuseA"] == "10001") {
		return ShopBox{
			ItemID:          templateID,
			Name:            name,
			Mode:            "random",
			MainPercent:     20,
			MaterialPercent: 80,
			MainRewards: []BoxRewardGrant{
				{Kind: "item", ID: 3000148, Quantity: 1},
				{Kind: "item", ID: 3000147, Quantity: 1},
			},
			MaterialRewards: []BoxRewardGrant{
				{Kind: "item", ID: 3000003, Quantity: 10},
				{Kind: "item", ID: 3000002, Quantity: 15},
				{Kind: "item", ID: 3000001, Quantity: 20},
			},
		}, true
	}

	// Tank upgrade super packs (nType == 27 with iReuseD tankID and 大礼包/盒子 in name).
	if tid, tErr := strconv.Atoi(row["iReuseD"]); tErr == nil && tid > 0 &&
		(strings.Contains(name, "大礼包") || strings.Contains(name, "盒子")) {
		rewards := []BoxRewardGrant{
			{Kind: "item", ID: 3000147, Quantity: 2},
			{Kind: "item", ID: 3000148, Quantity: 2},
			{Kind: "item", ID: 3000051, Quantity: 10},
			{Kind: "item", ID: 3000001, Quantity: 10},
		}
		if sid, _, hasShard := gd.FindTankShardItem(tid); hasShard {
			rewards = append(rewards, BoxRewardGrant{Kind: "item", ID: sid, Quantity: 5})
		}
		return fixedBox(templateID, name, false, rewards...), true
	}

	return ShopBox{}, false
}

func resolveItemPresentBox(gd *gamedata.Catalog, templateID int) (ShopBox, bool) {
	if gd == nil || templateID <= 0 {
		return ShopBox{}, false
	}
	grants := gd.ItemPresentGrants(templateID)
	if len(grants) == 0 {
		return ShopBox{}, false
	}
	row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(templateID)})
	if err != nil {
		return ShopBox{}, false
	}
	fixedRewards := make([]BoxRewardGrant, 0, len(grants))
	for _, g := range grants {
		qty := g.Count
		if qty <= 0 {
			qty = 1
		}
		switch g.GiveType {
		case 1:
			desc := resolveRewardDesc(nil, gd, "item", g.TargetID)
			fixedRewards = append(fixedRewards, BoxRewardGrant{
				Kind:        "item",
				ID:          g.TargetID,
				Quantity:    qty,
				SkipIfOwned: desc.Unique,
			})
		case 2:
			col, err := CoinTypeToCurrency(g.TargetID)
			if err != nil {
				continue
			}
			fixedRewards = append(fixedRewards, BoxRewardGrant{
				Kind:     "currency",
				ID:       col,
				Quantity: qty,
			})
		}
	}
	if len(fixedRewards) == 0 {
		return ShopBox{}, false
	}
	return ShopBox{
		ItemID:             templateID,
		Name:               row["szName"],
		Mode:               "fixed",
		AllowSameContainer: true,
		FixedRewards:       fixedRewards,
	}, true
}

// resolveTankEggBox builds a ShopBox from ItemTemplate_table.xml for tank eggs
// (either nType=69 or nType=27 egg items with an iReuseD target tank).
func resolveTankEggBox(gd *gamedata.Catalog, templateID int, onlyType69 bool) (ShopBox, bool) {
	if gd == nil || templateID <= 0 {
		return ShopBox{}, false
	}
	row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(templateID)})
	if err != nil {
		return ShopBox{}, false
	}
	nt := row["nType"]
	if onlyType69 {
		if nt != "69" {
			return ShopBox{}, false
		}
	} else {
		name := row["szName"]
		if nt != "27" || row["iReuseA"] == "10000" || row["iReuseA"] == "10001" ||
			(!strings.Contains(name, "蛋") && !strings.Contains(name, "Trứng")) {
			return ShopBox{}, false
		}
	}
	tankID, err := strconv.Atoi(row["iReuseD"])
	if err != nil || tankID <= 0 {
		return ShopBox{}, false
	}
	if _, err := gd.TableRow("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(tankID)}); err != nil {
		return ShopBox{}, false
	}

	box := ShopBox{
		ItemID:          templateID,
		Name:            row["szName"],
		Mode:            "random",
		DuplicatePolicy: "reject_owned_unique_main",
		MainRewards: []BoxRewardGrant{
			{Kind: "tank", ID: tankID, Quantity: 1},
		},
		MaterialRewards: defaultEggMaterials,
	}
	if shardID, _, hasShard := gd.FindTankShardItem(tankID); hasShard {
		shardRewards := make([]BoxRewardGrant, 0, 5)
		for qty := 1; qty <= 5; qty++ {
			shardRewards = append(shardRewards, BoxRewardGrant{
				Kind:     "item",
				ID:       shardID,
				Quantity: qty,
			})
		}
		box.ShardPercent = 90
		box.MainPercent = 5
		box.MaterialPercent = 5
		box.ShardRewards = shardRewards
	} else {
		box.MainPercent = 10
		box.MaterialPercent = 90
	}
	return box, true
}

func rewardKey(kind string, id any) string {
	switch v := id.(type) {
	case float64:
		return kind + ":" + strconv.FormatInt(int64(v), 10)
	case int:
		return kind + ":" + strconv.Itoa(v)
	case int64:
		return kind + ":" + strconv.FormatInt(v, 10)
	case string:
		return kind + ":" + v
	default:
		return fmt.Sprintf("%s:%v", kind, v)
	}
}

func grantIDInt(id any) (int, bool) {
	switch v := id.(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(v)
		return n, err == nil
	default:
		return 0, false
	}
}

// CanonicalJSON serializes value matching Python's
// json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':')).
func CanonicalJSON(value any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

// DigestSHA256 computes SHA-256 hex digest of CanonicalJSON(value).
func DigestSHA256(value any) (string, error) {
	raw, err := CanonicalJSON(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}
