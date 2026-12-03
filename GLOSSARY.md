# BangBang Server

Game server (Python hiện tại, đang được port sang Go) cho game xe tăng BangBang, phục vụ Flash client (Sixcube TCP, Flash Policy, HTTP CAPI; HTML5 client đã ngừng phát triển theo ADR-0009).

## Language

### Gameplay

**Tank**:
Xe tăng người chơi điều khiển, mỗi Tank có bộ kỹ năng riêng.
_Avoid_: Hero, character (Character là nhân vật tài khoản, khác Tank)

**Action**:
Kỹ năng/hành vi chiến đấu của một Tank.
_Avoid_: Skill (trừ khi nói đến bảng dữ liệu Skill)

**Arena**:
Một trận đấu đang chạy gồm bản đồ, các Tank, đạn và đối tượng bản đồ.
_Avoid_: Battle room, map instance

**Bot AI**:
Bộ điều khiển tự động cho một Tank không do người chơi điều khiển.
_Avoid_: NPC (NPC là đơn vị PvE, khác Bot AI)

**World Boss Round**:
Một vòng boss toàn cục chung cho mọi người chơi, có điểm và thưởng riêng.

### Người chơi & xã hội

**Profile**:
Danh tính một người chơi ở phía server (tài khoản, nhân vật, dữ liệu sở hữu).
_Avoid_: User, account

**World**:
Toàn bộ trạng thái chơi lưu theo một Profile.
_Avoid_: Save, savegame

**Room**:
Nơi người chơi tập hợp và chọn Tank trước khi vào trận.
_Avoid_: Lobby (Lobby là sảnh ngoài trận)

**Match**:
Một lượt chơi từ lúc vào Room tới lúc có kết quả và thưởng.

**Ledger**:
Sổ ghi bất biến mọi giao dịch kinh tế (cộng/trừ tiền, vật phẩm) để truy vết.

**CCU**:
Số người chơi online đồng thời.

### Giao thức & vận hành

**Sixcube Protocol**:
Giao thức nhị phân giữa Flash client và server qua Sixcube TCP (`:49119`, kèm Flash Socket Policy `:41843`) với khung độ dài và msgID.

**Session Lease**:
Ràng buộc giữa phiên đăng nhập/HTTP token, Profile và kết nối Sixcube TCP hoặc phiên quản trị đang hoạt động.

**Reconnect Grace**:
Khoảng thời gian (120 giây) trận được giữ để người chơi mất kết nối vào lại.

**Admin Buff**:
Công cụ quản trị chỉ chạy cục bộ để cấp buff/quà cho người chơi.

**Gamedata**:
Bộ bảng dữ liệu tĩnh của game (Tank, kỹ năng, đạn, map, shop...) lấy từ các file XML (`data/xmlpack/*.xml`) và static bundle export (`data/gamedata/`).

### Kiểm chứng port

**Oracle**:
Server Python được dùng làm chuẩn tham chiếu để so kết quả với bản Go.

**Golden Trace**:
Bản ghi kịch bản đầu vào cùng kết quả mong đợi do Oracle xuất ra.

**Observable State**:
Tập trạng thái có thể quan sát (HP, shield, vị trí, buff, cooldown, chuỗi sự kiện) dùng để so Oracle với bản Go.

**Parity**:
Mức độ bản Go cho kết quả giống Oracle theo từng tầng đã quy định.
