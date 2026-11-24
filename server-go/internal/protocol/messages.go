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
	MsgCLogin            uint16 = 51
	MsgCVersionCheck     uint16 = 52
	MsgCBind             uint16 = 54
	MsgCEnterWorld       uint16 = 56
	MsgCChatHeartbeat    uint16 = 60
	MsgCPing             uint16 = 61
	MsgCClientReady      uint16 = 72
	MsgCRenameCharacter  uint16 = 75
	MsgCSaveSettingFlags uint16 = 79
	MsgCSaveCharOptions  uint16 = 88
	MsgCFinalSync        uint16 = 165
	MsgCHallDisplay      uint16 = 607
	MsgCHallListLegacy   uint16 = 610

	// Rooms, prebattle, matchmaking, and battle lifecycle client-to-server IDs.
	MsgCPrimaryTank        uint16 = 200
	MsgCPrebattleSelect    uint16 = 215
	MsgCBattleLeave        uint16 = 509
	MsgCBattleForfeit      uint16 = 512
	MsgCBattleSceneReady   uint16 = 552
	MsgCRoomCreate         uint16 = 600
	MsgCRoomJoin           uint16 = 601
	MsgCRoomOp             uint16 = 602
	MsgCRoomMap            uint16 = 603
	MsgCRoomLoadProgress   uint16 = 605
	MsgCPrebattleCancel    uint16 = 611
	MsgCBattleExitAfterEnd uint16 = 613
	MsgCPrebattleLock      uint16 = 614
	MsgCRoomsV1Request     uint16 = 60006

	// Economy, shop, and inventory client-to-server IDs.
	MsgCSaleItem      uint16 = 151
	MsgCCleanUpCont   uint16 = 152
	MsgCUseItem       uint16 = 153
	MsgCBuyCosmetic   uint16 = 250
	MsgCShopV1Request uint16 = 60008

	// Progression client-to-server IDs (14b).
	MsgCExchangeCrystal    uint16 = 155
	MsgCBoosterFeed        uint16 = 156
	MsgCBoosterStrengthen  uint16 = 157
	MsgCBoosterRankUp      uint16 = 158
	MsgCBoosterTransfer    uint16 = 159
	MsgCBoosterEquip       uint16 = 166
	MsgCTankUpgrade        uint16 = 203
	MsgCTankStrengthen     uint16 = 204
	MsgCTankSkin           uint16 = 207
	MsgCTankHalo           uint16 = 210
	MsgCCrystalList        uint16 = 423
	MsgCCrystalSaveBoard   uint16 = 424
	MsgCCrystalRenameBoard uint16 = 425
	MsgCCrystalSell        uint16 = 426
	MsgCCrystalEquipBoard  uint16 = 427
	MsgCCrystalCraft       uint16 = 430
	MsgCCrystalQueryLimit  uint16 = 560

	// Social: Guild & Offline Mail client-to-server IDs (14c).
	MsgCGuildCreateTeam       uint16 = 68
	MsgCGuildCreate           uint16 = 69
	MsgCGuildRenameTeam       uint16 = 76
	MsgCGuildRename           uint16 = 77
	MsgCGuildSkillLearn       uint16 = 320
	MsgCGuildSkillUnlockSlot  uint16 = 321
	MsgCGuildSkillEquipSlot   uint16 = 322
	MsgCGuildJoinByInvite     uint16 = 651
	MsgCGuildLeave            uint16 = 652
	MsgCGuildKick             uint16 = 653
	MsgCGuildSetPost          uint16 = 654
	MsgCGuildSetConfig        uint16 = 655
	MsgCGuildApply            uint16 = 656
	MsgCGuildQueryApply       uint16 = 657
	MsgCGuildAcceptApply      uint16 = 658
	MsgCGuildRejectApply      uint16 = 659
	MsgCGuildUpgrade          uint16 = 660
	MsgCGuildSetChannel       uint16 = 661
	MsgCGuildSetNotice        uint16 = 662
	MsgCGuildSetRecruit       uint16 = 663
	MsgCGuildViewTeam         uint16 = 664
	MsgCGuildDisbandTeam      uint16 = 665
	MsgCGuildQuerySnapshot    uint16 = 666
	MsgCGuildView             uint16 = 667
	MsgCGuildMoveMember       uint16 = 668
	MsgCGuildInviteTeam       uint16 = 669
	MsgCGuildAcceptTeamInvite uint16 = 670
	MsgCGuildResearchSkill    uint16 = 672
	MsgCGuildInvite           uint16 = 778
	MsgCMailV1Request         uint16 = 60000

	// Battle client-to-server message IDs.
	MsgCBattleMove   uint16 = 501
	MsgCBattleSkill  uint16 = 503
	MsgCBattleAttack uint16 = 510
	MsgCBattleAim    uint16 = 514
)

// Server-to-client Sixcube message IDs used in lobby and session transport.
const (
	MsgSAuthOK                uint16 = 901
	MsgSAuthError             uint16 = 902
	MsgSVersionOK             uint16 = 903
	MsgSServerList            uint16 = 906
	MsgSRankAttrUpdate        uint16 = 85
	MsgSPingReply             uint16 = 1003
	MsgSEnterToken            uint16 = 1005
	MsgSCharPickApproved      uint16 = 1008
	MsgSCharacterData         uint16 = 1016
	MsgSAvatarUpdate          uint16 = 1023
	MsgSSettingFlags          uint16 = 1036
	MsgSCurrencyUpdate        uint16 = 1039
	MsgSCrystalLimit          uint16 = 1045
	MsgSCharOptions           uint16 = 1047
	MsgSBoosterActive         uint16 = 1056
	MsgSInventoryList         uint16 = 1100
	MsgSInventoryDelete       uint16 = 1103
	MsgSSettleAward           uint16 = 1104
	MsgSBoosterResult         uint16 = 1106
	MsgSGarageList            uint16 = 1150
	MsgSTankUpdate            uint16 = 1151
	MsgSTankUpgradeFail       uint16 = 1153
	MsgSTankHaloResult        uint16 = 1160
	MsgSLegacyProgress        uint16 = 1303
	MsgSMailUnreadCount       uint16 = 1230
	MsgSGuildSkillSlots       uint16 = 1350
	MsgSGuildSkillLearned     uint16 = 1351
	MsgSCrystalBoardDetails   uint16 = 1454
	MsgSCrystalBoardNames     uint16 = 1455
	MsgSCrystalSaveResult     uint16 = 1456
	MsgSCrystalRenameResult   uint16 = 1457
	MsgSCrystalSellResult     uint16 = 1459
	MsgSTip                   uint16 = 1501
	MsgSGuildBuddyList        uint16 = 1508
	MsgSCrystalExtraLimit     uint16 = 1524
	MsgSReturnLobby           uint16 = 1017
	MsgSEnterRoomOK           uint16 = 1700
	MsgSRoomOp                uint16 = 1701
	MsgSRoomMap               uint16 = 1704
	MsgSStartGame             uint16 = 1705
	MsgSLeaveBattle           uint16 = 1707
	MsgSLoadedRate            uint16 = 1709
	MsgSRoomCharChange        uint16 = 1711
	MsgSPrebattlePair         uint16 = 1721
	MsgSHallDisplayList       uint16 = 1724
	MsgSPrebattleSelected     uint16 = 1727
	MsgSPrebattleLocked       uint16 = 1728
	MsgSGuildInfo             uint16 = 1800
	MsgSGuildMemberLeft       uint16 = 1801
	MsgSGuildMemberKicked     uint16 = 1802
	MsgSGuildInviteNotify     uint16 = 1804
	MsgSGuildApplyList        uint16 = 1816
	MsgSGuildTeamInviteNotify uint16 = 1830
	MsgSGuildTeamMembers      uint16 = 1831
	MsgSGuildResearchList     uint16 = 1832
	MsgSChatConnected         uint16 = 3500
	MsgSMailV1Reply           uint16 = 60001
	MsgSRoomsV1Reply          uint16 = 60007
	MsgSShopV1Reply           uint16 = 60009

	// Battle server-to-client message IDs.
	MsgSBattleSelfData    uint16 = 1550
	MsgSBattleOtherList   uint16 = 1551
	MsgSBattleOtherEnter  uint16 = 1552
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
	68: {}, 69: {}, 70: {}, 71: {}, 75: {}, 76: {}, 77: {}, 78: {}, 79: {}, 88: {},
	153: {}, 155: {}, 156: {}, 157: {}, 158: {}, 159: {}, 166: {},
	200: {}, 203: {}, 204: {}, 207: {}, 210: {}, 250: {}, 304: {}, 558: {},
	320: {}, 321: {}, 322: {},
	423: {}, 424: {}, 425: {}, 426: {}, 427: {}, 430: {}, 560: {},
	651: {}, 652: {}, 653: {}, 654: {}, 655: {}, 656: {}, 657: {}, 658: {}, 659: {},
	660: {}, 661: {}, 662: {}, 663: {}, 664: {}, 665: {}, 666: {}, 667: {}, 668: {}, 669: {}, 670: {}, 671: {}, 672: {}, 673: {}, 674: {}, 675: {}, 676: {},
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
		600: {}, 601: {}, 602: {}, 603: {}, 605: {}, 607: {}, 610: {}, 611: {}, 613: {}, 614: {},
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
