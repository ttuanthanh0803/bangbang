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

// resolveShopBox resolves a box/egg configuration, preferring the 90/5/5 tank egg
// specification in ItemTemplate_table.xml when present, then ItemPresentTemplate_table.xml,
// and falling back to normal_shop_catalog.json.
func resolveShopBox(shopCat *NormalShopCatalog, gd *gamedata.Catalog, templateID int) (ShopBox, bool) {
	if box, ok := resolveTankEggBox(gd, templateID); ok {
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

// resolveTankEggBox builds a 90/5/5 ShopBox from ItemTemplate_table.xml for tank eggs
// whose description specifies: 90% 1-5 shards, 5% tank LV1, 5% common materials/silver.
func resolveTankEggBox(gd *gamedata.Catalog, templateID int) (ShopBox, bool) {
	if gd == nil || templateID <= 0 {
		return ShopBox{}, false
	}
	row, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(templateID)})
	if err != nil || row["nType"] != "69" {
		return ShopBox{}, false
	}
	desc := row["szDesc"]
	if !strings.Contains(desc, "Mở trứng: 90% nhận ngẫu nhiên") {
		return ShopBox{}, false
	}
	tankID, err := strconv.Atoi(row["iReuseD"])
	if err != nil || tankID <= 0 {
		return ShopBox{}, false
	}
	shardID, _, hasShard := gd.FindTankShardItem(tankID)
	if !hasShard {
		return ShopBox{}, false
	}

	shardRewards := make([]BoxRewardGrant, 0, 5)
	for qty := 1; qty <= 5; qty++ {
		shardRewards = append(shardRewards, BoxRewardGrant{
			Kind:     "item",
			ID:       shardID,
			Quantity: qty,
		})
	}

	return ShopBox{
		ItemID:          templateID,
		Name:            row["szName"],
		Mode:            "random",
		ShardPercent:    90,
		MainPercent:     5,
		MaterialPercent: 5,
		DuplicatePolicy: "reject_owned_unique_main",
		ShardRewards:    shardRewards,
		MainRewards: []BoxRewardGrant{
			{Kind: "tank", ID: tankID, Quantity: 1},
		},
		MaterialRewards: []BoxRewardGrant{
			{Kind: "currency", ID: "golden", Quantity: 10000},
			{Kind: "item", ID: 3000051, Quantity: 50},
			{Kind: "item", ID: 3000001, Quantity: 50},
			{Kind: "item", ID: 3000147, Quantity: 5},
			{Kind: "item", ID: 3000148, Quantity: 5},
		},
	}, true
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
