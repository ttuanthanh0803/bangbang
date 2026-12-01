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
	MsgCPlayerList         uint16 = 604
	MsgCRoomLoadProgress   uint16 = 605
	MsgCOutHall            uint16 = 608
	MsgCRejectRoomInvite   uint16 = 609
	MsgCPrebattleCancel    uint16 = 611
	MsgCLookScene          uint16 = 612
	MsgCBattleExitAfterEnd uint16 = 613
	MsgCPrebattleLock      uint16 = 614
	MsgCLookRoom           uint16 = 615
	MsgCRoomInvite         uint16 = 717
	MsgCSetBattleMode      uint16 = 559
	MsgCRoomsV1Request     uint16 = 60006
	MsgCQuestV1Request     uint16 = 60010

	// Economy, shop, and inventory client-to-server IDs.
	MsgCSaleItem               uint16 = 151
	MsgCCleanUpCont            uint16 = 152
	MsgCUseItem                uint16 = 153
	MsgCBuyCosmetic            uint16 = 250
	MsgCStageReapReward        uint16 = 74
	MsgCRequestPickCashback    uint16 = 80
	MsgCSuperVipChargeInfo     uint16 = 89
	MsgCDrawSuperVipChargeBack uint16 = 90
	MsgCDrawGift               uint16 = 164
	MsgCDrawGoldenPool         uint16 = 167
	MsgCVipDoubleAward         uint16 = 362
	MsgCShopV1Request          uint16 = 60008

	// Progression client-to-server IDs (14b).
	MsgCExchangeCrystal    uint16 = 155
	MsgCBoosterFeed        uint16 = 156
	MsgCBoosterStrengthen  uint16 = 157
	MsgCBoosterRankUp      uint16 = 158
	MsgCBoosterTransfer    uint16 = 159
	MsgCSplitItem          uint16 = 162
	MsgCBoosterEquip       uint16 = 166
	MsgCRequestRoulette          uint16 = 161
	MsgCOpenFuncNotifyUI         uint16 = 354
	MsgCCloseFuncNotifyUI        uint16 = 355
	MsgCRequestRouletteAwardList uint16 = 554
	MsgCTankUpgrade              uint16 = 203
	MsgCTankStrengthen     uint16 = 204
	MsgCTankSkin           uint16 = 207
	MsgCTankHalo           uint16 = 210
	MsgCBuyTankSkinChip    uint16 = 212
	MsgCGetTankSkin        uint16 = 213
	MsgCCompleteQuest      uint16 = 280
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
	MsgCGuildInviteTeam          uint16 = 669
	MsgCGuildAcceptTeamInvite    uint16 = 670
	MsgCGuildChangeTeamPvEFlag   uint16 = 671
	MsgCGuildResearchSkill       uint16 = 672
	MsgCGuildInvite           uint16 = 778
	MsgCRelationAdd           uint16 = 701
	MsgCRelationDelete        uint16 = 702
	MsgCRequestQuickAddFriend uint16 = 707
	MsgCDeleteSocialRelation  uint16 = 712
	MsgCRequestCharState      uint16 = 606
	MsgCRequestAddFriend      uint16 = 750
	MsgCApproveFriendApply    uint16 = 751
	MsgCApproveAllFriendApply uint16 = 752
	MsgCIgnoreFriendApply     uint16 = 753
	MsgCIgnoreAllFriendApply  uint16 = 754
	MsgCRequestFriendApplyList   uint16 = 755
	MsgCRequestRefreshFriendData uint16 = 756
	MsgCMailSend              uint16 = 270
	MsgCMailOperate           uint16 = 271
	MsgCMailPickUpItem        uint16 = 272
	MsgCMailV1Request         uint16 = 60000

	// Battle client-to-server message IDs.
	MsgCBattleMove   uint16 = 501
	MsgCBattleSkill  uint16 = 503
	MsgCBattleAttack uint16 = 510
	MsgCBattleAim    uint16 = 514

	// Chat client-to-server message IDs.
	MsgCChatMessage uint16 = 450
)

// Server-to-client Sixcube message IDs used in lobby and session transport.
const (
	MsgSAuthOK                uint16 = 901
	MsgSAuthError             uint16 = 902
	MsgSVersionOK             uint16 = 903
	MsgSServerList            uint16 = 906
	MsgSNotifyCashbackInfo    uint16 = 81
	MsgSRankAttrUpdate        uint16 = 85
	MsgSPingReply             uint16 = 1003
	MsgSEnterToken            uint16 = 1005
	MsgSCharPickApproved      uint16 = 1008
	MsgSCharacterData         uint16 = 1016
	MsgSNotifyAddLevel        uint16 = 1019
	MsgSNotifyCharExp         uint16 = 1020
	MsgSAvatarUpdate          uint16 = 1023
	MsgSSettingFlags          uint16 = 1036
	MsgSDrawGiftResult        uint16 = 1038
	MsgSCurrencyUpdate        uint16 = 1039
	MsgSCrystalLimit          uint16 = 1045
	MsgSCharOptions           uint16 = 1047
	MsgSNotifyVipChange       uint16 = 1049
	MsgSSuperVipChargeInfo    uint16 = 1052
	MsgSDrawSuperVipChargeBack uint16 = 1053
	MsgSBoosterActive         uint16 = 1056
	MsgSInventoryList         uint16 = 1100
	MsgSInventoryDelete       uint16 = 1103
	MsgSSettleAward           uint16 = 1104
	MsgSBoosterResult         uint16 = 1106
	MsgSNotifyRouletteCount         uint16 = 1030
	MsgSNotifyRouletteRet           uint16 = 1107
	MsgSNotifyRouletteAwardList     uint16 = 1515
	MsgSNotifyGlobalRouletteGiftNum uint16 = 4223
	MsgSGarageList            uint16 = 1150
	MsgSTankUpdate            uint16 = 1151
	MsgSTankUpgradeFail       uint16 = 1153
	MsgSTankHaloResult        uint16 = 1160
	MsgSTankSkinChipInfo      uint16 = 1163
	MsgSSkinChipResult        uint16 = 1164
	MsgSGetTankSkinResult     uint16 = 1165
	MsgSRepeatGiveTankSkin    uint16 = 1185
	MsgSLegacyProgress        uint16 = 1303
	MsgSNotifyStageReward     uint16 = 1306
	MsgSNotifyStageReapResult uint16 = 1307
	MsgSNotifyStageCleared    uint16 = 1308
	MsgSMailUnreadCount       uint16 = 1230
	MsgSMailList              uint16 = 1231
	MsgSMailInsideInfo        uint16 = 1232
	MsgSMailOperateResult     uint16 = 1233
	MsgSMailBriefUpdate       uint16 = 1234
	MsgSNotifyQuestList       uint16 = 1250
	MsgSNotifyQuestInfo       uint16 = 1251
	MsgSNotifyDeleteQuest     uint16 = 1252
	MsgSNotifyCompleteQuest   uint16 = 1253
	MsgSNotifyCompleteQuestFail uint16 = 1254
	MsgSGuildSkillSlots       uint16 = 1350
	MsgSGuildSkillLearned     uint16 = 1351
	MsgSCrystalBoardDetails   uint16 = 1454
	MsgSCrystalBoardNames     uint16 = 1455
	MsgSCrystalSaveResult     uint16 = 1456
	MsgSCrystalRenameResult   uint16 = 1457
	MsgSCrystalSellResult     uint16 = 1459
	MsgSTip                   uint16 = 1501
	MsgSGuildBuddyList        uint16 = 1508
	MsgSUpdateBuddyBrief      uint16 = 1509
	MsgSSetBattleMode         uint16 = 1521
	MsgSDrawGoldenPoolResult  uint16 = 1522
	MsgSCrystalExtraLimit     uint16 = 1524
	MsgSReturnLobby           uint16 = 1017
	MsgSEnterRoomOK           uint16 = 1700
	MsgSRoomOp                uint16 = 1701
	MsgSNotifyRoomAdd         uint16 = 1702
	MsgSNotifyPlayerList      uint16 = 1703
	MsgSRoomMap               uint16 = 1704
	MsgSStartGame             uint16 = 1705
	MsgSLeaveBattle           uint16 = 1707
	MsgSLoadedRate            uint16 = 1709
	MsgSRoomCharChange        uint16 = 1711
	MsgSAddPlayerList         uint16 = 1712
	MsgSDelPlayerList         uint16 = 1713
	MsgSUpdatePlayerList      uint16 = 1714
	MsgSNotifyRoomInvite      uint16 = 1715
	MsgSNotifyCharState       uint16 = 1716
	MsgSStartMatch            uint16 = 1719
	MsgSStopMatch             uint16 = 1720
	MsgSPrebattlePair         uint16 = 1721
	MsgSHallDisplayList       uint16 = 1724
	MsgSPrebattleSelected     uint16 = 1727
	MsgSPrebattleLocked       uint16 = 1728
	MsgSNeedRoomPassword      uint16 = 1729
	MsgSGuildInfo             uint16 = 1800
	MsgSGuildMemberLeft       uint16 = 1801
	MsgSGuildMemberKicked     uint16 = 1802
	MsgSGuildInviteNotify     uint16 = 1804
	MsgSGuildApplyList        uint16 = 1816
	MsgSGuildTeamInviteNotify uint16 = 1830
	MsgSGuildTeamMembers      uint16 = 1831
	MsgSGuildResearchList     uint16 = 1832
	MsgSRelationInit          uint16 = 1900
	MsgSRelationUpdate        uint16 = 1901
	MsgSRelationDelete        uint16 = 1902
	MsgSRelationAdd           uint16 = 1903
	MsgSRemoveSocialRelation  uint16 = 1911
	MsgSNotifyAddFriend          uint16 = 10001
	MsgSNotifyFriendApplyList    uint16 = 10002
	MsgSNotifyFriendApplyCount   uint16 = 10003
	MsgSNotifyApplyFriendResult  uint16 = 10004
	MsgSNotifyInitFriendData     uint16 = 10005
	MsgSNotifyRefreshFriendData  uint16 = 10006
	MsgSChatConnected         uint16 = 3500
	MsgSChatErrorInfo         uint16 = 3500
	MsgSSystemBulletin        uint16 = 3502
	MsgSSystemTemplateBlt     uint16 = 3505
	MsgSChatMessage           uint16 = 450
	MsgSMailV1Reply           uint16 = 60001
	MsgSRoomsV1Reply          uint16 = 60007
	MsgSShopV1Reply           uint16 = 60009
	MsgSQuestV1Reply          uint16 = 60011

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
	60000: {}, 60002: {}, 60004: {}, 60006: {}, 60008: {}, 60010: {},
	350: {}, 556: {}, 557: {}, 559: {},
	68: {}, 69: {}, 70: {}, 71: {}, 74: {}, 75: {}, 76: {}, 77: {}, 78: {}, 79: {}, 80: {}, 88: {}, 89: {}, 90: {},
	153: {}, 155: {}, 156: {}, 157: {}, 158: {}, 159: {}, 161: {}, 164: {}, 166: {}, 167: {},
	200: {}, 203: {}, 204: {}, 207: {}, 210: {}, 212: {}, 213: {}, 250: {}, 280: {}, 304: {}, 354: {}, 355: {}, 362: {}, 554: {}, 558: {},
	320: {}, 321: {}, 322: {},
	423: {}, 424: {}, 425: {}, 426: {}, 427: {}, 430: {}, 560: {},
	651: {}, 652: {}, 653: {}, 654: {}, 655: {}, 656: {}, 657: {}, 658: {}, 659: {},
	660: {}, 661: {}, 662: {}, 663: {}, 664: {}, 665: {}, 666: {}, 667: {}, 668: {}, 669: {}, 670: {}, 671: {}, 672: {}, 673: {}, 674: {}, 675: {}, 676: {},
	606: {}, 701: {}, 702: {}, 707: {}, 712: {},
	750: {}, 751: {}, 752: {}, 753: {}, 754: {}, 755: {}, 756: {},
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
		600: {}, 601: {}, 602: {}, 603: {}, 604: {}, 605: {}, 607: {}, 608: {}, 609: {}, 610: {}, 611: {}, 612: {}, 613: {}, 614: {}, 615: {}, 717: {},
	},
	RoleCHAT: {
		54:  {},
		60:  {},
		450: {},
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
