# Missing Battle Assets Audit & Recovery Report

- Total combat/skin assets scanned: **1062**
- Recovered PNG spritesheets written to `www/rez/`: **55**
- Missing `.swf` (have `.webp`/`.json` atlas in `bangbangclient`, need original `.swf` if visuals desired; protected from 99% hang by empty-SWF fallback): **23**
- Truly NO source anywhere (need original `.png`/`.swf` from external source): **27**

## 1. Truly Missing Assets (No Source Anywhere)

| Logical Path (`mdlist` key) | Hashed Path (`www/rez/...`) | Used By |
|---|---|---|
| `zh_CN/swf/buff/buff_jinglingwangzi_pf01_b02.swf` | `zh_CN/swf/buff/4899fefd80387746c7c4c098dd56ae31.swf` | skin:10251(Mũi Tên Thần) |
| `zh_CN/swf/buff/buff_jinglingwangzi_pf01_b03.swf` | `zh_CN/swf/buff/d85503d69172cb3e5e6d5f38bf773c04.swf` | skin:10251(Mũi Tên Thần) |
| `zh_CN/swf/buff/buff_jinglingwangzi_pf01_b11.swf` | `zh_CN/swf/buff/cfd75764bd643e9db78ef7293fdebd1a.swf` | skin:10251(Mũi Tên Thần) |
| `zh_CN/swf/skills/blow_gangtie01_pf01.swf` | `zh_CN/swf/skills/0cf2ee48b1a0ddb5ac4dec824037f2cb.swf` | skin:10126(Hồng Liên (Iron Man)) |
| `zh_CN/swf/skills/spidernet_changeplace02.swf` | `zh_CN/swf/skills/09a0682bc790a83808495ceb4a0b2cc6.swf` | skin:10142(Tơ Nhện Siêu Năng) |
| `zh_CN/swf/tank/death/ambulance_death.swf` | `zh_CN/swf/tank/death/813bd5ca48d9df535e5bf072e0a189be.swf` | skin:28() |
| `zh_CN/swf/tank/death/dragoncat_death.swf` | `zh_CN/swf/tank/death/92c0247b797fa1d3f069b9db6446e612.swf` | skin:11() |
| `zh_CN/swf/tank/death/heavyt3_death.swf` | `zh_CN/swf/tank/death/8303435170dd7d188055d64965dc3084.swf` | skin:14() |
| `zh_CN/tank/body/ambulance_body.png` | `zh_CN/tank/body/cfdd08934a67004ea2c0b8a6b6683dc2.png` | skin:28() |
| `zh_CN/tank/body/chaoxia_pf12_body.png` | `zh_CN/tank/body/038f148862534cb5148e99a6cf74d6f7.png` | skin:10653() |
| `zh_CN/tank/body/dianhun_pf01_body.swf` | `zh_CN/tank/body/ef47773ced4364b6501dde73f16f150a.swf` | skin:10614() |
| `zh_CN/tank/body/dragoncat_body.png` | `zh_CN/tank/body/feefcb99cdb9844837cfb09589fbdafe.png` | skin:11() |
| `zh_CN/tank/body/gangtiexia_pf06_body.swf` | `zh_CN/tank/body/5ff47993ab52bb0b6dddad7119d80443.swf` | skin:10126(Hồng Liên (Iron Man)) |
| `zh_CN/tank/body/heavyt3_body.png` | `zh_CN/tank/body/d8b3042036864458f0c27a19bdb0ce3b.png` | skin:14() |
| `zh_CN/tank/body/longtaizi01_body.swf` | `zh_CN/tank/body/5a1c439ad90a7d8291f42d70c95e1293.swf` | tank:10000094(Lạc Long Quân) |
| `zh_CN/tank/bullet/chaoren11.png` | `zh_CN/tank/bullet/8ba5bb29e9c4098e6bd7a6e34f95333b.png` | skin:10653() |
| `zh_CN/tank/bullet/dianhunSSS_xksp01.png` | `zh_CN/tank/bullet/61d4048a2a3e91c3b0512536a18a33d0.png` | skin:10614() |
| `zh_CN/tank/bullet/spidernet02.png` | `zh_CN/tank/bullet/4a19cb55c21702dbc416814148d50467.png` | skin:10142(Tơ Nhện Siêu Năng) |
| `zh_CN/tank/cannon/ambulance_cannon.png` | `zh_CN/tank/cannon/5ac4c3e2458fc49131d8d0cc28718dab.png` | skin:28() |
| `zh_CN/tank/cannon/chaoxia_pf12_cannon.png` | `zh_CN/tank/cannon/c7937658b3b81fe42b58a7f4b3e0c720.png` | skin:10653() |
| `zh_CN/tank/cannon/dianhun_pf01_cannon.swf` | `zh_CN/tank/cannon/f40c5f1187cabe041eb0be9582bae4dc.swf` | skin:10614() |
| `zh_CN/tank/cannon/dragoncat_cannon.png` | `zh_CN/tank/cannon/c44fd0c2424d98a7f0675f0f54a1639f.png` | skin:11() |
| `zh_CN/tank/cannon/feizao03_cannon.png` | `zh_CN/tank/cannon/feizao03_cannon.png` | tank:10000045(Bọt Biển) |
| `zh_CN/tank/cannon/gangtiexia_pf06_cannon.swf` | `zh_CN/tank/cannon/97e89da1e5f6656ddac163e7dacb917a.swf` | skin:10126(Hồng Liên (Iron Man)) |
| `zh_CN/tank/cannon/heavyt3_cannon.png` | `zh_CN/tank/cannon/30970fce1d980e7629b289532688457a.png` | skin:14() |
| `zh_CN/tank/cannon/longtaizi01_cannon.swf` | `zh_CN/tank/cannon/1704182b43c2b6a4da42047325376736.swf` | tank:10000094(Lạc Long Quân) |
| `zh_CN/tank/cannon/tortoise_cannon.png` | `zh_CN/tank/cannon/7d66ce40b4942e40bc0864e4bf7b1a3f.png` | skin:8() |

## 2. Missing SWF Files (Have Godot `.webp`/`.json` Atlas Only)

| Logical Path (`mdlist` key) | Hashed Path (`www/rez/...`) | Godot Atlas | Used By |
|---|---|---|---|
| `zh_CN/swf/skills/blow_heibao_pfr.swf` | `zh_CN/swf/skills/924a9142b5696803a65a0a4bbe7a3055.swf` | `a/e/blow/blow_heibao_pfr-0.webp (SWF needed for Flash)` | skin:10698(Ác Ma Trảm (Black Panther)) |
| `zh_CN/swf/skills/blow_nangua_pf01_k.swf` | `zh_CN/swf/skills/1fbc7e92b9d13c2f632b32ae84ae37ca.swf` | `a/e/blow/blow_nangua_pf01_k-0.webp (SWF needed for Flash)` | skin:10605(Ghost Pumpkin) |
| `zh_CN/swf/skills/blow_shiguangnvshen.swf` | `zh_CN/swf/skills/1f78ff132fc3a5ab0ce7361ef8801702.swf` | `a/e/blow/blow_shiguangnvshen-0.webp (SWF needed for Flash)` | tank:10000113(Nữ Thần Thời Gian) |
| `zh_CN/swf/skills/blow_shiguangnvshen_e.swf` | `zh_CN/swf/skills/17e7da5a4e079c4eac6d857a9dd275f3.swf` | `a/e/blow/blow_shiguangnvshen_e-0.webp (SWF needed for Flash)` | tank:10000113(Nữ Thần Thời Gian) |
| `zh_CN/swf/skills/bullet_sanli02.swf` | `zh_CN/swf/skills/bullet_sanli02.swf` | `a/e/link/bullet_sanli02.base-0.webp (SWF needed for Flash)` | skin:604(Mikasa II), skin:605(Mikasa III), tank:10000078(Mikasa) |
| `zh_CN/swf/skills/bullet_sanli02_pf01.swf` | `zh_CN/swf/skills/bullet_sanli02_pf01.swf` | `a/e/link/bullet_sanli02_pf01.base-0.webp (SWF needed for Flash)` | skin:10648(Xạ Thủ Bóng Đêm) |
| `zh_CN/swf/skills/bullet_sanli02_pf02.swf` | `zh_CN/swf/skills/bullet_sanli02_pf02.swf` | `a/e/link/bullet_sanli02_pf02.base-0.webp (SWF needed for Flash)` | skin:10649(Nữ Anh Hùng) |
| `zh_CN/swf/skills/bullet_yemo_e.swf` | `zh_CN/swf/skills/bullet_yemo_e.swf` | `a/e/link/bullet_yemo_e.base-0.webp (SWF needed for Flash)` | tank:10000115(Daredevil) |
| `zh_CN/swf/skills/longtaizibaozha.swf` | `zh_CN/swf/skills/a838fe25541378f7f94c6aa226e0d97d.swf` | `a/e/blow/longtaizibaozha-0.webp (SWF needed for Flash)` | tank:10000094(Lạc Long Quân) |
| `zh_CN/tank/body/heibao_pf01_body.swf` | `zh_CN/tank/body/c20a06913611f91827d3ed8d7c0ea07b.swf` | `a/c/9775.json (SWF needed for Flash)` | skin:10698(Ác Ma Trảm (Black Panther)) |
| `zh_CN/tank/body/nangua_pf02_body.swf` | `zh_CN/tank/body/44473c896a738f3f967001e080296bb0.swf` | `a/c/1009511.json (SWF needed for Flash)` | skin:10605(Ghost Pumpkin) |
| `zh_CN/tank/body/niumo_body_pf02.swf` | `zh_CN/tank/body/565fd79d75aa31a35b0d7c0d4e921eee.swf` | `a/c/9791.json (SWF needed for Flash)` | skin:10706(Cùng Kỳ (Ngưu Ma Vương)) |
| `zh_CN/tank/body/qiaoba_pf04_body.swf` | `zh_CN/tank/body/7eeaeed13ff6a8e88076dc9db4124636.swf` | `a/c/9503.json (SWF needed for Flash)` | skin:10601(NV Cứu Hộ) |
| `zh_CN/tank/body/shuren01_body.swf` | `zh_CN/tank/body/ce91bea2faae4331422248e475876403.swf` | `a/c/1005126.json (SWF needed for Flash)` | tank:10000002(Groot) |
| `zh_CN/tank/body/zuqiuxiaozi01_body.swf` | `zh_CN/tank/body/57d659341ca88dc643e3b4a3fd27468f.swf` | `a/c/6391.json (SWF needed for Flash)` | tank:10000111(Tsubasa) |
| `zh_CN/tank/cannon/heibao_pf01_cannon.swf` | `zh_CN/tank/cannon/00620a4263b0eb70b1b9e175869c9426.swf` | `a/c/9774.json (SWF needed for Flash)` | skin:10698(Ác Ma Trảm (Black Panther)) |
| `zh_CN/tank/cannon/lvbu04_cannon.swf` | `zh_CN/tank/cannon/5620cd561b6fe49d2ec624124b4c5aeb.swf` | `a/c/1006007.json (SWF needed for Flash)` | skin:574(Lữ Bố II) |
| `zh_CN/tank/cannon/nangua_pf02_cannon.swf` | `zh_CN/tank/cannon/83fa6eb84a87d929be0810aae096a19a.swf` | `a/c/1009510.json (SWF needed for Flash)` | skin:10605(Ghost Pumpkin) |
| `zh_CN/tank/cannon/niumo_cannon_pf02.swf` | `zh_CN/tank/cannon/b35569a75c4ef15289d22bf339d55e40.swf` | `a/c/9790.json (SWF needed for Flash)` | skin:10706(Cùng Kỳ (Ngưu Ma Vương)) |
| `zh_CN/tank/cannon/qiaoba_pf04_cannon.swf` | `zh_CN/tank/cannon/764651369d010040dcddeac7c06543a5.swf` | `a/c/9502.json (SWF needed for Flash)` | skin:10601(NV Cứu Hộ) |
| `zh_CN/tank/cannon/shuren01_cannon.swf` | `zh_CN/tank/cannon/66051abb1724eaaa60edd97d1d74fbdd.swf` | `a/c/1005125.json (SWF needed for Flash)` | tank:10000002(Groot) |
| `zh_CN/tank/cannon/sima01_cannon.swf` | `zh_CN/tank/cannon/bc6ce5b71a5f6bc6d6ffd7b127a3730f.swf` | `a/c/6702.json (SWF needed for Flash)` | tank:10000098(Tư Mã Ý) |
| `zh_CN/tank/cannon/zuqiuxiaozi01_cannon.swf` | `zh_CN/tank/cannon/309fc081b4e2f1ffc0345ce5571c549f.swf` | `a/c/6392.json (SWF needed for Flash)` | tank:10000111(Tsubasa) |

## 3. Recovered PNG Spritesheets

| Logical Path | Hashed Path (`www/rez/...`) | Source Atlas |
|---|---|---|
| `zh_CN/tank/blow/normal_bullet_blow.png` | `zh_CN/tank/blow/normal_bullet_blow.png` | `a/e/blow/normal_bullet_blow@6.json` |
| `zh_CN/tank/body/aisha02_body.png` | `zh_CN/tank/body/e8af2aeb3addee6e65cf48e731062288.png` | `a/c/6363.json` |
| `zh_CN/tank/body/dabai03_body.png` | `zh_CN/tank/body/7bb1d335746a7763f98bb467702e2e1d.png` | `a/c/1005966.json` |
| `zh_CN/tank/body/dabai04_body.png` | `zh_CN/tank/body/1e158bb547a4760d639fff09037a7bbd.png` | `a/c/1005968.json` |
| `zh_CN/tank/body/feiyi_pf04_body.png` | `zh_CN/tank/body/8b4612629c79d9d448293607a41003f9.png` | `a/c/9543.json` |
| `zh_CN/tank/body/gangtiexia_pf02_body.png` | `zh_CN/tank/body/fad3e8ef97e6a175eff0e7eeecc49185.png` | `a/c/7044.json` |
| `zh_CN/tank/body/gangtiexia_pf04_body.png` | `zh_CN/tank/body/667b8e3dcf1a0d4d1a0599fa48ba583a.png` | `a/c/7048.json` |
| `zh_CN/tank/body/haiyao_pf01_body.png` | `zh_CN/tank/body/6b08aa1c0cc1f47a7a85a06519e89465.png` | `a/c/9683.json` |
| `zh_CN/tank/body/lvbu04_body.png` | `zh_CN/tank/body/d0531fc6446a397c78a01bdfce10bd5a.png` | `a/c/1006006.json` |
| `zh_CN/tank/body/minions_body_vn.png` | `zh_CN/tank/body/d1d57e32662b8be5d0c9acb1f6c93135.png` | `a/c/9009.json` |
| `zh_CN/tank/body/nazi01_body.png` | `zh_CN/tank/body/d7ee670f538935f2295e1f046c4dde2f.png` | `a/c/6257.json` |
| `zh_CN/tank/body/nezha01_body.png` | `zh_CN/tank/body/ccf2c009313354aa9c26f5edcc8d9ccf.png` | `a/c/6200.json` |
| `zh_CN/tank/body/qiaoba_pf05_body.png` | `zh_CN/tank/body/1c6142aac84cd8e2c5664f31a6c8317d.png` | `a/c/1007070.json` |
| `zh_CN/tank/body/shiguangnvshen01_body.png` | `zh_CN/tank/body/862189aa0d0002c959fd400943012d48.png` | `a/c/6403.json` |
| `zh_CN/tank/body/sima01_body.png` | `zh_CN/tank/body/c120063d8858665eba2baeb6df3efa5e.png` | `a/c/6701.json` |
| `zh_CN/tank/body/suolong04_body.png` | `zh_CN/tank/body/3893d11156259119eda16ffe3ac75a94.png` | `a/c/1006046.json` |
| `zh_CN/tank/body/taidixiong_pf01_body.png` | `zh_CN/tank/body/faac531fb5d40d20b7c19aa05a508064.png` | `a/c/7242.json` |
| `zh_CN/tank/body/wangzi_pf01_body.png` | `zh_CN/tank/body/102f854e76b63978a4ef9de50d283ff6.png` | `a/c/7302.json` |
| `zh_CN/tank/body/yankai01_body.png` | `zh_CN/tank/body/617e03e76c650767fae824df25c57b18.png` | `a/c/6379.json` |
| `zh_CN/tank/body/zhuge01_body.png` | `zh_CN/tank/body/d5a3ef5a44039da87606cb00d5259f79.png` | `a/c/6221.json` |
| `zh_CN/tank/bullet/bullet_gangtie01_pf01.png` | `zh_CN/tank/bullet/8c5d828e3570a4d4f62ea6800be82403.png` | `a/e/bullet/bullet_gangtie01_pf01@6.json` |
| `zh_CN/tank/bullet/bullet_gangtie02_pf01.png` | `zh_CN/tank/bullet/597775db17901bde685b8021acb4e8cd.png` | `a/e/bullet/bullet_gangtie02_pf01@6.json` |
| `zh_CN/tank/bullet/bullet_haiyao01_pf01.png` | `zh_CN/tank/bullet/9e952e1435b37c399c0be5caac9fe878.png` | `a/e/bullet/bullet_haiyao01_pf01@4.json` |
| `zh_CN/tank/bullet/bullet_haiyao02_pf01.png` | `zh_CN/tank/bullet/f906b984eb2cb9d1b8a8b8d63dd360fd.png` | `a/e/bullet/bullet_haiyao02_pf01@6.json` |
| `zh_CN/tank/bullet/bullet_heibao_pf.png` | `zh_CN/tank/bullet/18ae07ffadd56c26c8bf176770b756ec.png` | `a/e/bullet/bullet_heibao_pf@6.json` |
| `zh_CN/tank/bullet/bullet_heibao_pfk.png` | `zh_CN/tank/bullet/f08108a0337d16d16cad8fed6a3613d0.png` | `a/e/bullet/bullet_heibao_pfk@4.json` |
| `zh_CN/tank/bullet/bullet_heibao_pfr.png` | `zh_CN/tank/bullet/2c98dcdc6d0ff2139a5d0be55832a135.png` | `a/e/bullet/bullet_heibao_pfr@6.json` |
| `zh_CN/tank/bullet/bullet_jinglingwanzi_pf01.png` | `zh_CN/tank/bullet/53dd045451c3ca84b88cb52718c47c9d.png` | `a/e/bullet/bullet_jinglingwanzi_pf01.json` |
| `zh_CN/tank/bullet/bullet_jinglingwanzi_pf01_e.png` | `zh_CN/tank/bullet/469cb0028257cec98bade5f1cb866012.png` | `a/e/bullet/bullet_jinglingwanzi_pf01_e@4.json` |
| `zh_CN/tank/bullet/bullet_jinglingwanzi_pf01_k.png` | `zh_CN/tank/bullet/c1cfc98da01b7fc4b0133539c1d49aff.png` | `a/e/bullet/bullet_jinglingwanzi_pf01_k@4.json` |
| `zh_CN/tank/bullet/bullet_longtaizi01.png` | `zh_CN/tank/bullet/526d40d28b96acacb7708acc8be691ea.png` | `a/e/bullet/bullet_longtaizi01@6.json` |
| `zh_CN/tank/bullet/bullet_longtaizi02.png` | `zh_CN/tank/bullet/014bedab99c4e89b548d3a88f8a9d031.png` | `a/e/bullet/bullet_longtaizi02@8.json` |
| `zh_CN/tank/bullet/bullet_nanguache_pf01_k.png` | `zh_CN/tank/bullet/c4b41df4b97d0dd9f035f796d207c98a.png` | `a/e/bullet/bullet_nanguache_pf01_k@5.json` |
| `zh_CN/tank/bullet/bullet_niumo_pf01.png` | `zh_CN/tank/bullet/f59cb580007f739fa8340907e094f708.png` | `a/e/bullet/bullet_niumo_pf01@6.json` |
| `zh_CN/tank/bullet/bullet_shiguangnvshen.png` | `zh_CN/tank/bullet/d2ecdcaf367fb21389a11c39fc6df1d1.png` | `a/e/bullet/bullet_shiguangnvshen@6.json` |
| `zh_CN/tank/bullet/bullet_shiguangnvshen_e.png` | `zh_CN/tank/bullet/aba83c39d10afcc707037521e6bbabc8.png` | `a/e/bullet/bullet_shiguangnvshen_e@6.json` |
| `zh_CN/tank/bullet/bullet_xiaolimao02_pf01.png` | `zh_CN/tank/bullet/cd6b48a561c0dbc088b7e9f180e6de32.png` | `a/e/bullet/bullet_xiaolimao02_pf01@6.json` |
| `zh_CN/tank/bullet/guihuonangua_pf02.png` | `zh_CN/tank/bullet/be4b44415dd81341a2e754f4ad02f4d8.png` | `a/e/bullet/guihuonangua_pf02@9.json` |
| `zh_CN/tank/bullet/mianhuatang_pf01.png` | `zh_CN/tank/bullet/cd3ce9b8a8d726c713b5eb0ecb160a99.png` | `a/e/bullet/mianhuatang_pf01@4.json` |
| `zh_CN/tank/bullet/nanguatou_pf02.png` | `zh_CN/tank/bullet/ebbb57b9722ea7aa50d0f9a6fcf90505.png` | `a/e/bullet/nanguatou_pf02@5.json` |
| `zh_CN/tank/bullet/youlingdajun_pf02.png` | `zh_CN/tank/bullet/120d9615830d6affd6afeb128b1d1dd0.png` | `a/e/bullet/youlingdajun_pf02@6.json` |
| `zh_CN/tank/cannon/aisha02_cannon.png` | `zh_CN/tank/cannon/8d4bc284434e1f8eb5ef192fc245f2c5.png` | `a/c/6364.json` |
| `zh_CN/tank/cannon/dabai04_cannon.png` | `zh_CN/tank/cannon/9501b509229dd5b6a6d761f575d968d4.png` | `a/c/1005969.json` |
| `zh_CN/tank/cannon/feiyi_pf04_cannon.png` | `zh_CN/tank/cannon/bea032b2587632a7f85804c8ee73e319.png` | `a/c/9542.json` |
| `zh_CN/tank/cannon/gangtiexia_pf02_cannon.png` | `zh_CN/tank/cannon/70a040f203ae9c143819f21b09a72bfd.png` | `a/c/7043.json` |
| `zh_CN/tank/cannon/gangtiexia_pf04_cannon.png` | `zh_CN/tank/cannon/15271503c19d1f1d047e19ca5101fc44.png` | `a/c/7047.json` |
| `zh_CN/tank/cannon/haiyao_pf01_cannon.png` | `zh_CN/tank/cannon/14a5722ccc7cfd177704b7c59f9f1f79.png` | `a/c/9682.json` |
| `zh_CN/tank/cannon/nazi01_cannon.png` | `zh_CN/tank/cannon/e60083d4f4778d4637548fa494815abd.png` | `a/c/6258.json` |
| `zh_CN/tank/cannon/nezha01_cannon.png` | `zh_CN/tank/cannon/bb03bed0f47c1869e7da20ed5575ab5b.png` | `a/c/6201.json` |
| `zh_CN/tank/cannon/qiaoba_pf05_cannon.png` | `zh_CN/tank/cannon/7a2dbdada793fc8f557e1acce41b81e7.png` | `a/c/1007071.json` |
| `zh_CN/tank/cannon/shiguangnvshen01_cannon.png` | `zh_CN/tank/cannon/bc7d83604302ce9b3951aa6df76754bb.png` | `a/c/6404.json` |
| `zh_CN/tank/cannon/suolong04_cannon.png` | `zh_CN/tank/cannon/53238f9abf00a64e4bcfadbfccc6d138.png` | `a/c/1006047.json` |
| `zh_CN/tank/cannon/wangzi_pf01_cannon.png` | `zh_CN/tank/cannon/fe57a8e9656c932bf38505176ebf5d3a.png` | `a/c/7301.json` |
| `zh_CN/tank/cannon/yankai01_cannon.png` | `zh_CN/tank/cannon/9ef5d22076cf499098c813f413df3b18.png` | `a/c/6380.json` |
| `zh_CN/tank/cannon/zhuge01_cannon.png` | `zh_CN/tank/cannon/9aacd5d638de24628951f4d18d69ead0.png` | `a/c/6222.json` |
