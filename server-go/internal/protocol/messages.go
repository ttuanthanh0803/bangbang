// Package protocol implements Sixcube binary framing, codecs, and packet builders.
package protocol

// Connection role identifiers for /html5/ws?role=...
const (
	RoleAUTH = "AUTH"
	RoleGATE = "GATE"
	RoleCHAT = "CHAT"
)

// Client-to-server Sixcube message IDs used in M1/M3/M4/M8 transport.
const (
	MsgCLogin             uint16 = 51
	MsgCVersionCheck      uint16 = 52
	MsgCBind              uint16 = 54
	MsgCEnterWorld        uint16 = 56
	MsgCChatHeartbeat     uint16 = 60
	MsgCPing              uint16 = 61
	MsgCClientReady       uint16 = 72
	MsgCSaveSettingFlags  uint16 = 79
	MsgCSaveCharOptions   uint16 = 88
	MsgCFinalSync         uint16 = 165
	MsgCHallDisplay       uint16 = 607
	MsgCHallListLegacy    uint16 = 610

	// Rooms, prebattle, matchmaking, and battle lifecycle client-to-server IDs.
	MsgCPrimaryTank      uint16 = 200
	MsgCPrebattleSelect  uint16 = 215
	MsgCBattleLeave      uint16 = 509
	MsgCBattleForfeit    uint16 = 512
	MsgCBattleSceneReady uint16 = 552
	MsgCRoomCreate       uint16 = 600
	MsgCRoomJoin         uint16 = 601
	MsgCRoomOp           uint16 = 602
	MsgCRoomLoadProgress uint16 = 605
	MsgCPrebattleCancel  uint16 = 611
	MsgCBattleExitAfterEnd uint16 = 613
	MsgCPrebattleLock    uint16 = 614
	MsgCRoomsV1Request   uint16 = 60006

	// Economy, shop, and inventory client-to-server IDs.
	MsgCUseItem       uint16 = 153
	MsgCBuyCosmetic   uint16 = 250
	MsgCShopV1Request uint16 = 60008

	// Battle client-to-server message IDs.
	MsgCBattleMove   uint16 = 501
	MsgCBattleSkill  uint16 = 503
	MsgCBattleAttack uint16 = 510
	MsgCBattleAim    uint16 = 514
)

// Server-to-client Sixcube message IDs used in lobby and session transport.
const (
	MsgSAuthOK           uint16 = 901
	MsgSAuthError        uint16 = 902
	MsgSVersionOK        uint16 = 903
	MsgSServerList       uint16 = 906
	MsgSRankAttrUpdate   uint16 = 85
	MsgSPingReply        uint16 = 1003
	MsgSEnterToken       uint16 = 1005
	MsgSCharPickApproved uint16 = 1008
	MsgSCharacterData    uint16 = 1016
	MsgSAvatarUpdate     uint16 = 1023
	MsgSSettingFlags     uint16 = 1036
	MsgSCurrencyUpdate   uint16 = 1039
	MsgSCharOptions      uint16 = 1047
	MsgSInventoryList    uint16 = 1100
	MsgSGarageList       uint16 = 1150
	MsgSLegacyProgress   uint16 = 1303
	MsgSTip              uint16 = 1501
	MsgSReturnLobby      uint16 = 1017
	MsgSEnterRoomOK      uint16 = 1700
	MsgSRoomOp           uint16 = 1701
	MsgSRoomMap          uint16 = 1704
	MsgSStartGame        uint16 = 1705
	MsgSLeaveBattle      uint16 = 1707
	MsgSLoadedRate       uint16 = 1709
	MsgSRoomCharChange   uint16 = 1711
	MsgSPrebattlePair    uint16 = 1721
	MsgSHallDisplayList  uint16 = 1724
	MsgSPrebattleSelected uint16 = 1727
	MsgSPrebattleLocked  uint16 = 1728
	MsgSChatConnected    uint16 = 3500
	MsgSRoomsV1Reply     uint16 = 60007
	MsgSShopV1Reply      uint16 = 60009

	// Battle server-to-client message IDs.
	MsgSBattleSelfData    uint16 = 1550
	MsgSBattleOtherList   uint16 = 1551
	MsgSBattleRespawn     uint16 = 1553
	MsgSBattleStopMove    uint16 = 1554
	MsgSBattleSpawnObj    uint16 = 1556
	MsgSBattleBuffAdd     uint16 = 1558
	MsgSBattleBuffRemove  uint16 = 1559
	MsgSBattleAttrSync    uint16 = 1560
	MsgSBattleScoreboard  uint16 = 1561
	MsgSBattleRetarget    uint16 = 1562
	MsgSBattleScene       uint16 = 1564
	MsgSBattleKillFeed    uint16 = 1566
	MsgSBattleCooldown    uint16 = 1572
	MsgSBattleCooldownChg uint16 = 1579
	MsgSBattleBuffUpdate  uint16 = 1581
	MsgSBattleInterrupt   uint16 = 1583
	MsgSBattleEnter       uint16 = 1586
	MsgSBattleBeamAim     uint16 = 1603
	MsgSBattleCombatText  uint16 = 1605
	MsgSBattleSettlement  uint16 = 1708
	MsgSBattleScorePK     uint16 = 1710
	MsgSBattleScoreOccupy uint16 = 1731
	MsgSBattleScoreDeath  uint16 = 1733
)

var m8Messages = map[uint16]struct{}{
	60000: {}, 60002: {}, 60004: {}, 60006: {}, 60008: {},
	350: {}, 556: {}, 557: {},
	68: {}, 69: {}, 75: {}, 76: {}, 77: {}, 78: {}, 79: {}, 88: {},
	153: {}, 155: {}, 156: {}, 157: {}, 158: {}, 159: {}, 166: {},
	200: {}, 203: {}, 204: {}, 207: {}, 210: {}, 250: {}, 304: {}, 558: {},
	320: {}, 321: {}, 322: {},
	423: {}, 424: {}, 425: {}, 426: {}, 427: {}, 430: {},
	651: {}, 652: {}, 653: {}, 654: {}, 655: {}, 656: {}, 657: {}, 658: {}, 659: {},
	660: {}, 662: {}, 663: {}, 665: {}, 666: {}, 668: {}, 669: {}, 670: {}, 672: {},
	778: {},
}

var roleBaseAllowed = map[string]map[uint16]struct{}{
	RoleAUTH: {
		51: {},
		52: {},
	},
	RoleGATE: {
		52: {}, 54: {}, 56: {}, 61: {}, 72: {}, 165: {},
		215: {}, 501: {}, 503: {}, 509: {}, 510: {}, 512: {}, 514: {}, 552: {},
		600: {}, 601: {}, 602: {}, 605: {}, 607: {}, 610: {}, 611: {}, 613: {}, 614: {},
	},
	RoleCHAT: {
		54: {},
		60: {},
	},
}

// IsValidRole reports whether role is one of AUTH, GATE, or CHAT.
func IsValidRole(role string) bool {
	_, ok := roleBaseAllowed[role]
	return ok
}

// IsM8Message reports whether msgID is an allowed outside-battle M8 message ID.
func IsM8Message(msgID uint16) bool {
	_, ok := m8Messages[msgID]
	return ok
}

// IsAllowedMessage reports whether msgID is allowed on the given connection role.
func IsAllowedMessage(role string, msgID uint16) bool {
	allowed, ok := roleBaseAllowed[role]
	if !ok {
		return false
	}
	if _, ok := allowed[msgID]; ok {
		return true
	}
	if role == RoleGATE {
		return IsM8Message(msgID)
	}
	return false
}
