package economy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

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
	Kind     string `json:"kind"`
	ID       any    `json:"id"` // int for tank/item, string ("cash"/"golden"/"gift") for currency
	Quantity int    `json:"quantity"`
}

// ShopBox describes a fixed or 10%/90% random box inside normal_shop_catalog.json.
type ShopBox struct {
	ItemID          int              `json:"itemId"`
	Name            string           `json:"name"`
	Mode            string           `json:"mode"`
	MainPercent     int              `json:"main_percent,omitempty"`
	MaterialPercent int              `json:"material_percent,omitempty"`
	DuplicatePolicy string           `json:"duplicate_policy,omitempty"`
	MainRewards     []BoxRewardGrant `json:"main_rewards,omitempty"`
	MaterialRewards []BoxRewardGrant `json:"material_rewards,omitempty"`
	FixedRewards    []BoxRewardGrant `json:"fixed_rewards,omitempty"`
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

// PublicCatalogPayload builds the JSON payload served by /capi/normalshopquery.php
// matching Python's normal_shop.public_catalog().
func (c *NormalShopCatalog) PublicCatalogPayload() map[string]any {
	boxesOut := make(map[string]any, len(c.Boxes))
	for key, box := range c.Boxes {
		b := map[string]any{
			"itemId": box.ItemID,
			"name":   box.Name,
			"mode":   box.Mode,
		}
		if box.MainPercent != 0 {
			b["main_percent"] = box.MainPercent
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
		if len(box.MaterialRewards) > 0 {
			b["material_rewards"] = c.describeGrants(box.MaterialRewards)
		}
		if len(box.FixedRewards) > 0 {
			b["fixed_rewards"] = c.describeGrants(box.FixedRewards)
		}
		boxesOut[key] = b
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
	}
	return desc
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
