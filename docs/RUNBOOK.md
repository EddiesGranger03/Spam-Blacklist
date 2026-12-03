# Runbook vận hành: filter 3 lớp, snapshot, leader, Pub/Sub

Dành cho người trực vận hành. Cơ chế được mô tả ở [LUONG_VA_DANH_MUC_HAM.md](LUONG_VA_DANH_MUC_HAM.md) (Luồng 1 và 3); số đo ở [SCALE_TEST.md](SCALE_TEST.md). Mỗi mục dưới đây là một tình huống: dấu hiệu, nguyên nhân, việc cần làm, và điều **không** cần làm.

## 0. Mô hình trong 30 giây

- Mỗi pod giữ filter trong RAM, gồm 3 lớp: **static** (binary fuse 8, ~1,13 byte/key, dựng từ snapshot), **delta** (Bloom nhỏ cho hash thêm sau snapshot) và **removed** (tập chính xác cho hash bị gỡ sau snapshot). Lớp nào nói "không có" thì chắc chắn không có; "có thể có" luôn được Postgres xác nhận, nên filter sai chỉ làm chậm, không làm sai kết quả.
- **Snapshot** của lớp static nằm trong Postgres (`filter_snapshots` + `filter_snapshot_chunks`, migration 006), kèm con trỏ `(xid, seq)` của `change_log`. Pod mới tải snapshot, kiểm checksum rồi **replay `change_log` sau con trỏ**: không quét `blacklist_entries`.
- **Leader** là pod giữ advisory lock `727275` (một session Postgres riêng). Chỉ leader quét bảng và ghi snapshot (mỗi `FILTER_SNAPSHOT_INTERVAL`). Lock tự nhả khi session chết, pod khác tiếp quản ở lần poll kế (`FILTER_SNAPSHOT_POLL`). Lỗi dựng/lưu snapshot được thử lại với **backoff mũ có jitter** (`FILTER_RETRY_BASE` đến `FILTER_RETRY_MAX`) và khi `Save` lỗi thì leader **giữ filter đã dựng trong RAM, chỉ thử lại Save, không quét lại bảng**.
- **Đồng bộ giữa pod**: pod ghi publish `{seq_max, [hash, op]}` lên Redis sau commit; pod nhận áp ngay hash `add` rồi đọc `change_log` để áp đúng thứ tự (kể cả `remove`). `change_log` là nguồn sự thật; Pub/Sub chỉ để nhanh. Safety poll (`SAFETY_POLL_INTERVAL`) bắt message bị mất; mất Redis thì quay về poll nhanh (`POLL_INTERVAL`).

## 1. Biến cấu hình liên quan

| Biến | Mặc định | Ý nghĩa và khi nào đổi |
|---|---|---|
| `FILTER_SNAPSHOT_INTERVAL` | `1h` | Leader dựng snapshot mới mỗi chừng này. Ngắn hơn = replay lúc khởi động ngắn hơn nhưng tốn một lần quét bảng mỗi lần. Phải nhỏ hơn nhiều so với 23h (xem `MaxAge` bên dưới) |
| `FILTER_SNAPSHOT_POLL` | `30s` | Chu kỳ mỗi pod tìm snapshot mới, và chu kỳ thử giành leader. Cũng là thời gian tối đa để một pod mới nhận ra leader cũ đã chết |
| `FILTER_SNAPSHOT_KEEP` | `3` | Số snapshot giữ lại (mỗi cái ≈ 1,13 byte × số hash) |
| `FILTER_BOOTSTRAP_TIMEOUT` | `10m` | Pod không phải leader chờ snapshot quá lâu thì ghi **log lỗi** mỗi chừng này (vẫn tiếp tục chờ, `/readyz` 503) |
| `FILTER_SCAN_BATCH` | `5000` | Số dòng mỗi trang khi leader quét bảng, tối đa 5000 (giá trị lớn hơn bị hạ về 5000 để mỗi query nhẹ cho DB) (keyset trên `id`, từng partition một) |
| `FILTER_SCAN_PAUSE` | `2ms` | Nghỉ giữa các trang để không đè Postgres khi quét. Tăng khi DB đang chịu tải; đặt `0` khi rebuild thủ công lúc ít tải |
| `FILTER_RETRY_BASE` | `5s` | Chờ bao lâu sau lần dựng/lưu snapshot lỗi đầu tiên; gấp đôi mỗi lần lỗi liên tiếp, có jitter (50% đến 100% giá trị tính được) |
| `FILTER_RETRY_MAX` | `10m` | Trần của thời gian chờ đó (jitter không bao giờ vượt trần) |
| `FILTER_DELTA_REBUILD_RATIO` | `0.7` | F10: leader dựng snapshot **sớm** khi số hash thêm sau snapshot ≥ tỉ lệ này × sức chứa delta (sức chứa = 5% số phần tử static, tối thiểu 1.048.576). Vượt 1,0 thì FPR delta tăng vọt (4× sức chứa đo được FPR 48%). Số âm = tắt |
| `FILTER_REMOVED_REBUILD_MAX` | `1000000` | F10: ... hoặc khi removed-set (map chính xác, ~24 đến 48 B/hash, khi nó khác rỗng, `Test` lấy read-lock cho các khóa mà bộ lọc báo "có thể có") chứa từng này hash (~48 MB/pod). Số âm = tắt |
| `FILTER_FP_BITS` | `8` | độ rộng vân tay của lớp cố định: `8` (~9 bit/entry, dương giả ~0,39% mỗi khóa) hoặc `16` (~18 bit/entry, ~0,0015%). Một URL tra nhiều khóa nên `16` giảm URL sạch phải xuống DB từ ~2,4% còn ~0,01–0,02%. Cách bật: mục 17. |
| `FILTER_MIN_REBUILD_GAP` | `5m` | F10: khoảng cách tối thiểu giữa lần snapshot trước và một lần dựng sớm, để import dài không làm leader quét bảng liên tục. Dựng sớm vẫn tuân backoff `FILTER_RETRY_*` |
| `SAFETY_POLL_INTERVAL` | `30s` | Khi đang subscribe Redis: poll `change_log` thưa chừng này, chỉ để bắt message bị mất. **Đây là cận trên độ trễ khi mất message** |
| `POLL_INTERVAL` | `1s` | Poll nhanh khi KHÔNG có Redis (không cấu hình hoặc đang mất). **Đây là cận trên độ trễ khi mất Redis** |
| `SYNC_CHANNEL` | `vsf:changes` | Kênh Pub/Sub. Dùng chung một Redis cho nhiều môi trường thì phải đổi, nếu không staging đánh thức production (vô hại về đúng sai nhưng gây poll thừa) |
| `FILTER_VERIFY_INTERVAL` | `1m` | Chu kỳ bộ kiểm tra âm tính giả (mục 11). `0` = tắt |
| `FILTER_VERIFY_SAMPLE` | `1000` | Số hash BLACKLIST lấy mẫu mỗi chu kỳ. Chi phí ≈ đọc `3 × SAMPLE / số dòng mỗi trang` trang ngẫu nhiên (~50 trang cho 1000) trên read pool |
| `BLOOM_EXPECTED_ITEMS` | `10000000` | Chỉ còn là gợi ý dung lượng cho lần quét đầu; không phải giới hạn |

Giới hạn cố định trong code (không có biến môi trường): `MaxAge` = `changeLogRetention − 1h` = **23h** (snapshot già hơn bị từ chối vì `change_log` sau con trỏ có thể đã bị xóa; `change_log` giữ 24h); timeout publish 250 ms; ping Pub/Sub mỗi 5 s; backoff subscribe lại 1 s đến 15 s.

## 2. Deploy (rolling restart)

**Bình thường**: cứ rolling restart. Có snapshot hợp lệ thì mỗi pod mới sẵn sàng sau khoảng 0,1 đến 0,3 s ở 10M hash (đo thật, xem SCALE_TEST) mà **không đọc một dòng nào của `blacklist_entries`**. Pod cũ chưa tắt vẫn phục vụ.

**Triển khai lần đầu / sau khi xóa snapshot / sau xoay `DATA_PEPPER` (hash đổi hết)**: chưa có snapshot hợp lệ. N pod khởi động cùng lúc thì **chỉ một pod (leader) quét bảng**, các pod còn lại không ready (`/readyz` 503) cho tới khi leader ghi xong snapshot. Thời gian ≈ thời gian quét (12 đến 14 s ở 10M, tuyến tính theo số dòng: ước tính ~20 phút ở 1 tỷ dòng chưa đo). Vì vậy:

1. Đừng đặt readiness probe/`maxUnavailable` sao cho tất cả pod cũ bị tắt trước khi có một pod mới ready. Với deploy đầu tiên của tính năng này, hãy dựng snapshot trước khi tắt pod cũ: khởi động **một** pod mới, chờ log `filter snapshot built`, rồi mới rolling phần còn lại.
2. `FILTER_BOOTSTRAP_TIMEOUT` chỉ là ngưỡng cảnh báo, không bắt pod thoát.

**Xoay `DATA_PEPPER` (`cmd/rotate-pepper`, OFFLINE)**: `value_hash` của mọi dòng đổi, snapshot cũ (vẫn đúng checksum) chứa hash pepper cũ; nếu được cài, **mọi số BLACKLIST bị báo an toàn** (phát hiện G1, SCALE_TEST mục 10). Quy trình:

1. Dừng **mọi** instance (kể cả leader).
2. Chạy `rotate-pepper` (dry-run trước, rồi chạy thật). Lần chạy thật **xóa mọi snapshot không thuộc hash domain của pepper mới** ngay từ đầu (kết quả có `SnapshotsDropped`, audit `entry.pepper_rotate` có `snapshots_dropped`), rồi mới ghi lại các dòng. Chạy lại sau khi bị ngắt vẫn an toàn.
3. Khởi động lại với `DATA_PEPPER` mới theo quy trình cold deploy ở trên: không có snapshot hợp lệ → một leader quét bảng, các pod khác chờ (503) tới khi có snapshot mới.
4. Xác nhận: `SELECT id, domain_id, created_at FROM filter_snapshots WHERE complete AND NOT corrupt;` chỉ còn bản mới (một `domain_id` duy nhất); `vsf_bloom_false_negative_total` = 0.

Lớp bảo vệ thứ hai (kể cả khi quên bước 2 hoặc xóa snapshot bằng tay thất bại): mỗi snapshot mang **hash domain** = 8 byte đầu HMAC(khóa blind suy từ pepper, `"vsf-filter-domain-v1"`) (không lộ pepper; chạy không mã hóa dùng hằng `PlainDomain`), lưu ở header file (format v2) và cột `filter_snapshots.domain_id` (migration 008). Pod chỉ liệt kê/cài snapshot cùng domain; snapshot khác domain bị bỏ qua (log `filter snapshot built under another DATA_PEPPER; skipping it`), **không** bị đánh dấu corrupt, và được `Prune` xóa sau 1 ngày. Snapshot format v1 (trước bản sửa) có domain 0, không bao giờ khớp → sau khi nâng cấp, lần khởi động đầu cũng là cold deploy.

**Sau `cmd/rekey`** (chỉ đổi `DATA_KEY`, không đổi pepper): hash không đổi, snapshot vẫn dùng được.

## 3. Pod không ready (`/readyz` 503)

| Dấu hiệu trong log | Nghĩa là | Việc làm |
|---|---|---|
| `still waiting for a filter snapshot from the leader` | Chưa có snapshot hợp lệ và pod này không phải leader | Tìm pod giữ lock: `SELECT pid, application_name, state, now()-query_start FROM pg_stat_activity WHERE pid IN (SELECT pid FROM pg_locks WHERE locktype='advisory' AND objid=727275 AND granted);`. Có kết quả = leader đang quét, cứ chờ. Không có kết quả = không pod nào dám làm leader: kiểm tra pod còn chạy `syncer.Run`, kết nối primary |
| `filter full build failed` / `filter snapshot build failed; will retry after backoff` | Leader quét lỗi (mất kết nối DB, hết RAM) | Xem `err`. Pod tự thử lại với backoff mũ (5 s, 10 s, 20 s … tối đa 10 phút). Hết RAM: quét cần ≈ 8 byte/key cho slice khóa + ≈ 24 byte/key khi dựng (mục 8 trong SCALE_TEST) |
| `filter snapshot is corrupt; flagging it and trying an older one` | Một snapshot hỏng, đã bị đánh dấu `corrupt`; pod thử bản cũ hơn | Thường không cần làm gì (mục 4) |
| `no usable filter snapshot: asked the leader to build one` | Không còn snapshot tốt; pod đã ghi yêu cầu rebuild | Leader sẽ dựng ở lần poll kế (mục 4). Nếu mãi không thấy `filter snapshot built`: kiểm tra có leader không (mục 9) và `filter snapshot … failed; will retry after backoff` |
| `filter snapshot save failed; will retry after backoff` | `Save` lỗi (đĩa đầy, mất kết nối primary). Filter đã dựng được **giữ trong RAM**, lần sau chỉ thử lại Save | Sửa nguyên nhân (đĩa, DB). Không cần restart; theo dõi `vsf_filter_snapshot_pending_save` và `vsf_filter_snapshot_consecutive_failures` |
| `snapshot … is … old (max 23h)` (`ErrStale`) | Leader không dựng snapshot suốt 23h; replay không còn an toàn | Mục 5: ép rebuild |

## 4. Snapshot hỏng

Hành vi (đã test với 10M hash, xem SCALE_TEST): pod duyệt các snapshot theo thứ tự **mới đến cũ**. Snapshot sai checksum, thiếu chunk hoặc sai metadata **không bao giờ được cài**; nó bị **đánh dấu `corrupt`** trong `filter_snapshots` (cột `corrupt`, `corrupt_reason`) nên không pod nào thử lại, rồi pod dùng bản tốt kế tiếp và replay `change_log` sau con trỏ của nó. Không quét bảng. Bản quá cũ (hơn 23 giờ) thì bỏ qua, không đánh dấu hỏng. Lỗi tạm thời (mất kết nối DB lúc đọc) **không** đánh dấu gì.

Khi **không còn** bản nào dùng được, pod ghi một **yêu cầu rebuild** (`filter_rebuild_requests`, bộ đếm `requests`/`handled`). Chỉ một yêu cầu được ghi tại một thời điểm dù bao nhiêu pod cùng hỏi; leader (đang chạy hay vừa khởi động) thấy `requests > handled` thì dựng ngay (vẫn tuân backoff khi lỗi) và đặt `handled` = `requests` sau khi lưu xong. Vậy không còn tình trạng pod mới chờ tới lần dựng theo lịch (mặc định 1 giờ).

Kiểm tra và can thiệp thủ công (hiếm khi cần):

```sql
SELECT id, items, size_bytes, chunks, complete, corrupt, corrupt_reason, created_at FROM filter_snapshots ORDER BY id DESC;
SELECT requests, handled, updated_at FROM filter_rebuild_requests;   -- requests > handled = đang chờ leader dựng
-- ép dựng lại ngay (leader sẽ làm ở lần poll kế):
UPDATE filter_rebuild_requests SET requests = handled + 1 WHERE requests <= handled;
-- đánh dấu tay một bản nghi ngờ (pod sẽ dùng bản cũ hơn):
UPDATE filter_snapshots SET corrupt = true, corrupt_reason = 'manual' WHERE id = <id>;
```

Bản hỏng được giữ 1 ngày để điều tra rồi `Prune` xóa. Snapshot dở dang (leader bị kill giữa lúc ghi) **không cần dọn**: `Save` chạy trong một transaction, kill giữa chừng thì Postgres rollback sạch (đã test: 0 dòng mồ côi). Dòng `complete=false` cũ quá 1 giờ cũng bị `Prune` xóa.

Theo dõi: metric `vsf_filter_snapshot_fallbacks_total` (dùng bản cũ), `vsf_filter_snapshot_corrupt_flagged_total`, `vsf_filter_rebuild_requests_total`; `/readyz` (loopback) có mục `snapshot`.

## 5. Rebuild thủ công

Khi nào: nghi filter sai (`vsf_bloom_false_negative_total` > 0, phải luôn bằng 0), sau khi sửa dữ liệu trực tiếp bằng SQL (không qua API nên không có dòng `change_log`), sau xoay `DATA_PEPPER`, hoặc leader không dựng được snapshot suốt gần 23h.

1. Cách nhẹ nhất khi có leader đang chạy: ghi yêu cầu rebuild (câu `UPDATE filter_rebuild_requests …` ở mục 4); leader dựng ở lần poll kế (≤ `FILTER_SNAPSHOT_POLL`) và mọi pod nhận snapshot mới. Không cần restart.
   Muốn loại bỏ hoàn toàn snapshot cũ (xoay pepper đã tự làm việc này, xem mục 2): `DELETE FROM filter_snapshots;` (an toàn: pod đang chạy giữ filter trong RAM) rồi ghi yêu cầu rebuild như trên.
2. Nếu không có leader nào đang chạy: restart **một** pod; nó giành lock và dựng. Pod khác đang chạy sẽ tự nhận snapshot mới ở lần poll kế. Nếu xóa snapshot rồi restart toàn bộ thì áp dụng mục 2 (cold deploy).
3. Quét tốn đọc toàn bảng: làm lúc ít tải; tăng `FILTER_SCAN_PAUSE` để nhường DB, hoặc đặt `FILTER_SCAN_PAUSE=0` nếu cần nhanh và DB rảnh.
4. Xác nhận: log `filter snapshot built` (có `items`, `bytes`, `took`) và `SELECT id, items, complete FROM filter_snapshots`.

Pod **đang chạy** không tự dựng lại từ bảng: nó chỉ áp snapshot mới do leader ghi. (Vì thế sau khi sửa dữ liệu bằng SQL trực tiếp, hash bị gỡ vẫn còn trong filter pod cũ cho đến khi pod nhận snapshot mới; hash thêm trực tiếp bằng SQL thì filter không biết, nên check có thể trả "an toàn" sai cho tới lúc snapshot kế. Luôn sửa qua API/store để có `change_log`.)

## 6. Redis down

Dấu hiệu: log `redis pub/sub subscription lost`, metric `vsf_sync_subscribed` = 0, `vsf_sync_fallback_total` tăng, log `change notification publish failed`, `/readyz` có cảnh báo.

Hệ thống chạy tiếp, **không sai dữ liệu**:
- Ghi vẫn thành công (publish là best-effort, bị chặn bởi `REDIS_OP_TIMEOUT` 100 ms; breaker mở thì gần 0).
- Mỗi pod chuyển sang poll `change_log` mỗi `POLL_INTERVAL` (1 s): độ trễ đồng bộ tăng từ vài ms lên ≤ 1 s (đã đo).
- Cache kết quả (`REDIS_ADDR`) và rate limit cũng dùng Redis: cache lỗi thì check đi xuống DB (chậm hơn), rate limit **cho qua** (fail-open).

**Redis treo** (`docker pause`, mạng đen: TCP nhận nhưng không trả lời) khác Redis chết: trước F9 mỗi check mất 5 s. Nay mọi thao tác Redis trên đường request bị chặn ở `REDIS_OP_TIMEOUT` (mặc định 100 ms); sau `REDIS_BREAKER_FAILURES` (3) lỗi liên tiếp, breaker mở và bỏ qua Redis trong `REDIS_BREAKER_COOLOFF` (2 s) rồi thử lại một lệnh. Dấu hiệu: `vsf_redis_breaker_open` = 1, `vsf_redis_breaker_short_circuits_total` tăng, `vsf_cache_errors_total`/`vsf_ratelimit_backend_errors_total` tăng. Hệ quả chấp nhận được: không có cache (tải DB tăng theo tỉ lệ miss), rate limit và quota **không còn hiệu lực** (fail-open) trong lúc treo, publish lỗi (pod khác bắt kịp qua poll). Đừng tăng `REDIS_OP_TIMEOUT` để "ít lỗi hơn": nó cộng thẳng vào độ trễ check khi Redis có sự cố.

Việc làm: khôi phục Redis. Khi Redis về, mỗi pod subscribe lại với backoff 1 s đến 15 s và **resync ngay** (đọc `change_log` từ con trỏ) nên không mất thay đổi nào. Không cần restart pod. Nếu Redis down lâu và tải DB tăng vì poll 1 s × số pod: tăng `POLL_INTERVAL` (đánh đổi độ trễ).

## 7. Đồng bộ chậm hoặc lệch giữa các pod

1. `vsf_sync_subscribed` = 1 ở mọi pod? Nếu không: mục 6.
2. `vsf_sync_publish_to_apply_seconds` (histogram): p99 nên ở mức mili giây. Cao bất thường nghĩa là pod nhận bận (SyncNow chậm vì DB) chứ không phải Redis.
3. `changefeed_lag_seconds` và `/readyz`: lần poll thành công gần nhất > 30 s thì pod báo not ready.
4. Một giao dịch mở rất lâu trên Postgres giữ `xmin`: `/readyz` cảnh báo `changefeed_stalled`. Hash **thêm** vẫn được áp ngay; hash **gỡ** (op=2, WHITELIST/xóa) bị hoãn đến khi giao dịch đó đóng, để không gây âm tính giả. Tìm và xử lý giao dịch treo (`pg_stat_activity`, `state='idle in transaction'`).
5. Có replica: `vsf_sync_catchup_wait_seconds` cao hoặc `vsf_sync_catchup_total{result="timeout"}` tăng = replica trễ (mục 10).
6. Mất message đơn lẻ: tự lành ≤ `SAFETY_POLL_INTERVAL` (30 s mặc định). Không cần làm gì.

## 8. Leader chết

Không cần làm gì. Session Postgres của leader chết thì advisory lock nhả ngay; pod khác giành lock ở lần `FILTER_SNAPSHOT_POLL` kế (tối đa 30 s) và dựng snapshot khi đến hạn `FILTER_SNAPSHOT_INTERVAL`. Trong lúc không có leader, mọi pod vẫn phục vụ và vẫn đồng bộ bằng `change_log`; hậu quả duy nhất là snapshot cũ dần (ảnh hưởng thời gian replay của pod khởi động mới, và nếu quá 23h thì mục 3).

## 9. Kiểm tra nhanh trạng thái

```sql
SELECT id, items, size_bytes, chunks, complete, created_at, now()-created_at AS age FROM filter_snapshots ORDER BY id DESC;
SELECT max(seq) AS head, count(*) FILTER (WHERE created_at > now() - interval '1 hour') AS last_hour FROM change_log;
SELECT pid, application_name, now()-backend_start AS up FROM pg_stat_activity
 WHERE pid IN (SELECT pid FROM pg_locks WHERE locktype='advisory' AND objid=727275 AND granted);   -- leader hiện tại
```

Metric Prometheus (mỗi pod):

| Metric | Ý nghĩa |
|---|---|
| `vsf_filter_leader` | 1 nếu pod này đang giữ lock leader |
| `vsf_filter_snapshot_age_seconds`, `vsf_filter_snapshot_id` | tuổi và id snapshot mà filter đang phục vụ được dựng từ đó |
| `vsf_filter_snapshot_consecutive_failures` | số lần dựng/lưu lỗi liên tiếp (đang backoff nếu > 0) |
| `vsf_filter_snapshot_pending_save` | 1 = đã dựng xong, đang chờ Save thành công |
| `vsf_filter_snapshot_build_failures_total`, `..._save_failures_total` | tổng lỗi quét/dựng và lỗi lưu |
| `vsf_filter_snapshot_fallbacks_total`, `..._corrupt_flagged_total` | số lần dùng bản cũ, số snapshot đã đánh dấu hỏng |
| `vsf_filter_rebuild_requests_total` | số yêu cầu rebuild pod này đã ghi |

Gợi ý cảnh báo: `vsf_filter_snapshot_consecutive_failures > 3` trong 15 phút (leader không lưu được), `sum(vsf_filter_leader) == 0` quá `2 × FILTER_SNAPSHOT_POLL` (không có leader), `vsf_filter_snapshot_age_seconds > 3 × FILTER_SNAPSHOT_INTERVAL`. Lớp delta (F10): `vsf_filter_delta_fill_ratio` (≥ 0,7 thì leader dựng sớm; > 1 kéo dài nghĩa là leader không dựng được hoặc `FILTER_MIN_REBUILD_GAP` quá dài so với tốc độ import), `vsf_filter_removed_items`, `vsf_filter_pressure_rebuilds_total` (số lần dựng sớm; tăng đều mỗi 5 phút trong lúc import lớn là bình thường). Cảnh báo gợi ý: `vsf_filter_delta_fill_ratio > 1` quá 15 phút.

`/readyz` (chỉ từ loopback) thêm mục `snapshot` (leader, snapshot_id, cursor, snapshot_age, số lỗi, pending_save, fallbacks…) và các cảnh báo `filter_snapshot_failing`, `filter_snapshot_old`. Những cảnh báo này **không** làm pod not-ready: filter đã sẵn sàng thì vẫn phục vụ đúng.

## 10. Nhiều instance và replica: lưu ý đã biết (chưa sửa)

Chi tiết và cách tái hiện ở [SCALE_TEST.md](SCALE_TEST.md) mục 9 và 10.

- **Khóa advisory (F5)**: leader giữ `pg_try_advisory_lock(727275)` trùng khóa của chuỗi audit. Triệu chứng: thao tác ghi ở portal admin (đăng nhập, tạo/sửa entry) treo ~10 s rồi lỗi khi có leader. Kiểm tra: `SELECT pid, wait_event_type, wait_event, left(query,60) FROM pg_stat_activity WHERE wait_event = 'advisory';`. Chưa có workaround trong cấu hình; cần sửa code (đổi khóa leader).
- **`READ_DATABASE_URL` (F6, ĐÃ SỬA)**: message Pub/Sub có thể tới trước khi replica nhận dòng `change_log`. Feed giờ tự thử lại catch-up với backoff 5 ms → 1 s (tối đa 10 s) tới khi đọc được `seq_max` đã báo; trong lúc chờ (`Pending`), checker hỏi lại primary khi replica nói "không khớp" và không cache kết quả âm. Không có cấu hình mới. Theo dõi: `vsf_sync_replica_behind_total` (số lần replica chậm), `vsf_sync_catchup_wait_seconds` (thời gian chờ bắt kịp, p99 nên ≈ độ trễ replica), `vsf_sync_catchup_total{result="timeout"}` (> 0: replica trễ > 10 s, xem `pg_stat_replication`; khi đó quay về safety poll), `vsf_check_negative_uncached_total`.
- **Khởi động lần đầu trên DB rỗng (F7)**: bật pod đầu tiên, chờ `/readyz` = 200, rồi mới bật các pod còn lại; đặt chính sách khởi động lại khi lỗi.
- **Chạy nhiều máy**: xem SCALE_TEST.md mục 5 (biến môi trường, kiểm chứng bằng `go run ./cmd/multitest -nodes ...`).

## 11. Âm tính giả của filter (bộ kiểm tra `internal/verify`)

Mỗi pod, mỗi `FILTER_VERIFY_INTERVAL`, lấy mẫu `FILTER_VERIFY_SAMPLE` hash của dòng `status='BLACKLIST'` chưa hết hạn
(`TABLESAMPLE SYSTEM` trên read pool, không `ORDER BY random()`) và kiểm tra filter trong RAM có chứa chúng. Hash thiếu chỉ
bị tính là âm tính giả sau khi: SyncNow → vẫn thiếu → DB còn dòng hiệu lực (ghi nhận `id:xmin`) → SyncNow lần 2 → vẫn
thiếu → DB đọc lại cho cùng `id:xmin`. Nhờ vậy dòng vừa ghi chưa đồng bộ, dòng vừa bị xóa/WHITELIST, dòng bị sửa giữa
chừng **không** gây báo động giả (được đếm trong `vsf_filter_verify_suspect_discarded_total{reason=synced|gone|changed}`).

Metric:

| Metric | Ý nghĩa |
|---|---|
| `vsf_filter_verify_checked_total` | số hash đã kiểm tra |
| `vsf_filter_verify_false_negative_total` | âm tính giả đã xác nhận. **Phải luôn bằng 0** |
| `vsf_filter_verify_suspect_discarded_total{reason}` | nghi vấn bị loại vì là race (bình thường > 0 khi ghi nhiều) |
| `vsf_filter_verify_errors_total` | chu kỳ lỗi (DB/sync) |
| `vsf_filter_verify_duration_seconds` | thời gian một chu kỳ |

Cảnh báo nên đặt:

- **Page ngay**: `increase(vsf_filter_verify_false_negative_total[10m]) > 0`.
- **Bộ kiểm tra không chạy**: `rate(vsf_filter_verify_checked_total[10m]) == 0` trên pod ready (trong 15 phút), hoặc `increase(vsf_filter_verify_errors_total[15m]) > 5`.
- **Chậm**: `histogram_quantile(0.99, rate(vsf_filter_verify_duration_seconds_bucket[30m])) > 5` (giảm `FILTER_VERIFY_SAMPLE` hoặc xem tải replica).
- Theo dõi (không page): `rate(vsf_filter_verify_suspect_discarded_total{reason="synced"}[1h])` tăng mạnh = đồng bộ trễ (xem mục 7).

Khi phát hiện, pod tự làm (không cần người):

1. Log `ERROR filter FALSE NEGATIVE ... hash=<16 hex>` (chỉ hash, không có số điện thoại/URL).
2. Thêm lại hash đó vào filter (`healed=true`): chặn spam lọt qua cho riêng hash đó ngay lập tức.
3. Ghi một yêu cầu rebuild (`filter_rebuild_requests`): leader dựng snapshot mới từ bảng; các pod nạp snapshot mới sẽ sạch.
4. `/readyz` (loopback) có cảnh báo `filter_verify` trong 1 giờ. Pod **vẫn ready**: gạt nó khỏi load balancer không làm các
   pod khác đúng hơn, và hash bị thiếu đã được vá.

Người trực cần làm:

1. Xem phạm vi: chỉ một pod hay nhiều pod (`sum by (pod) (increase(vsf_filter_verify_false_negative_total[1h]))`).
   Vài hash là đã nghiêm trọng: mẫu 1000/phút trên hàng chục triệu dòng mà vẫn trúng nghĩa là tỉ lệ thiếu thật lớn hơn nhiều.
2. Một pod: khởi động lại pod đó (nạp lại snapshot + replay). Nhiều/tất cả pod: lỗi ở snapshot hoặc ở luồng ghi
   `change_log`: rebuild thủ công (mục 5) và đánh dấu snapshot đang dùng là hỏng (mục 4).
3. Tra hash trong DB (hash là `value_hash` dạng hex của BIGINT): `SELECT id, status, expires_at, updated_at FROM
   blacklist_entries WHERE value_hash = x'<hash>'::bigint;` và `SELECT * FROM change_log WHERE value_hash = x'<hash>'::bigint
   ORDER BY seq;`. Nghi vấn đã biết: `change_log` op=2 gỡ **theo hash**; nếu nhiều dòng chung một `value_hash` mà chỉ
   một dòng bị xóa/WHITELIST, hash bị gỡ dù dòng BLACKLIST còn lại → đúng là âm tính giả (bộ kiểm tra sẽ bắt được).
4. Sau rebuild, xác nhận `vsf_filter_verify_false_negative_total` ngừng tăng ít nhất 3 chu kỳ.

## 12. Tín hiệu domain giả (lookalike)

Mỗi check type `url` tính `lookalike_of` / `lookalike_reason` (package `internal/lookalike`): skeleton theo Unicode UTS #39
(`confusables.txt` 18.0.0 nhúng trong binary, giấy phép Unicode v3 ở `internal/lookalike/data/LICENSE-UNICODE.txt`) so với
danh sách domain được bảo vệ. Không truy cập DB/Redis, không cache, không đổi quyết định blacklist/whitelist.

- **Khởi động**: log `lookalike detection enabled protected_domains=<n>`. Dựng bảng ~4 ms. `LOOKALIKE_PROTECTED_FILE` thiếu,
  quá 1 MB, hoặc có dòng không phải domain đăng ký được (vd `com.vn`) thì server **từ chối khởi động** (lỗi cấu hình phải lộ ngay).
- **Thêm domain bảo vệ** (vd domain của khách hàng): ghi vào file (một domain mỗi dòng, subdomain tự rút về eTLD+1),
  đặt `LOOKALIKE_PROTECTED_FILE`, rolling restart. Không cần sửa code. Muốn thêm vào danh sách mặc định: sửa
  `internal/lookalike/data/protected.txt` rồi chạy `go test ./internal/lookalike` (test khẳng định không domain nào trong danh sách bị gắn cờ).
- **Báo nhầm** (một domain hợp lệ bị gắn cờ): thêm entry WHITELIST cho domain đó (URL khớp WHITELIST thì bỏ tín hiệu),
  hoặc thêm nó vào `LOOKALIKE_PROTECTED_FILE` nếu đó là domain của chính tổ chức được bảo vệ.
- **Cập nhật dữ liệu Unicode**: tải `https://www.unicode.org/Public/security/latest/confusables.txt` đè lên
  `internal/lookalike/data/confusables.txt`, sửa dòng phiên bản trong `internal/lookalike/confusables.go`, chạy test.
- **Bổ sung ngoài file Unicode** (`extraConfusables` và `addOneForI`): `м т ь к κ` giống `m t b k`; `1` thay `i` trong tên thương hiệu
  (tối đa 5 chữ `i` mỗi tên), chỉ nhận khi host thật có số `1`. Đều tính lúc khởi động, đường check không thêm lần tra map nào.
  Đo 2026-12-03 trên 1 triệu domain giả tổng hợp: nêu đúng thương hiệu 26,2% → 85,3%, không có tín hiệu 365 → 0; phần còn lại
  (14,7%, chứa `σ`) chỉ có `mixed_script`. Tranco top 1M: 0 → 3 domain bị gắn cờ (`1cloud.ru`, `1cloud.fm` giống `icloud.com`;
  `byb1t.site` giống `bybit.com`). Số 0/1.000.000 bên dưới là trước bổ sung này.
- **Metric**: `vsf_check_lookalike_total{reason}` (`confusable`, `combo`, `subdomain`, `mixed_script`). Không page; theo dõi
  xu hướng. Tăng đột biến `confusable`/`combo` thường là một chiến dịch phishing mới: tra log truy cập của client gọi API để
  lấy domain rồi cân nhắc thêm entry BLACKLIST.
- **Tỉ lệ báo nhầm đo được** (2026-11-22, Tranco top 1M, list ID `46YLX`, https://tranco-list.eu/list/46YLX): **0 / 1.000.000**
  domain bị gắn cờ (cả 1.389 domain IDN trong list), tức cận trên báo nhầm < 0,0001% trên domain phổ biến. Hai luật cố ý
  KHÔNG bật vì đo thấy nhiễu: typo khoảng cách sửa 1 với thương hiệu ≥ 6 ký tự gắn cờ 783 domain (0,078%, hầu hết hợp lệ:
  `tiktokv.com`, `wikimedia.org`, `cloud.com`, `otpbank.ru`), combo chữ thật gắn cờ 785 domain (0,079%: `google-analytics.com`,
  `apple-dns.net`, `youtube-nocookie.com`). Đo lại: tải `top-1m.csv` rồi
  `LOOKALIKE_TRANCO_FILE=/path/top-1m.csv go test -run Tranco -v ./internal/lookalike` (đặt thêm
  `LOOKALIKE_TRANCO_MAX_RATE=0.0001` để fail khi vượt ngưỡng). Lưu ý: top list gần như không chứa domain lừa đảo nên phép đo
  này chỉ đo báo nhầm, không đo tỉ lệ bắt được (phần đó do unit test các cặp homoglyph phủ).
- **Giới hạn đã biết**: không bắt typosquat không phải homoglyph (`gooogle.com`, `vietcombnak.com`), chữ thật khác TLD
  (`google.net`), chữ thật trong combo (`login-gmail.com`), `vv`~`w` (không có trong confusables.txt). Thương hiệu có
  label < 4 ký tự (`acb`, `vib`, `be`, `x`) chỉ được bảo vệ ở mức cả domain (`аcb.com.vn`), không ở mức label khác TLD.

## 13. Service AI ghi vào blacklist (`POST /v1/ai/verdicts`)

Hợp đồng API cho team AI: README mục "API cho service AI". Luồng: AI gửi lô → chuẩn hóa từng URL → tra trạng thái khóa
(2 truy vấn cho cả lô: entry hiện có + bảng `ai_entries`) → quyết định theo luật "admin thắng AI" → ghi bằng
`store.CreateEntry` / `store.UpdateEntryIfUnchanged` (change_log + audit + Pub/Sub, y như form admin) → ghi thông báo vào
`ai_notifications` → admin xử lý trên **/admin/ai**.

- **Cấp key cho team AI**: trang *API keys* (role `admin`) → tạo key, tích `ai_write` (bỏ `check` nếu team đó không cần
  check), đặt "Cỡ batch tối đa" = cỡ lô của AI (vd 1000), RPS/quota phù hợp. Key cũ vẫn là `check`, không đổi gì.
  Đổi quyền key đang dùng: ô "Quyền" + "Lưu quyền" trên dòng của key (audit `apikey.scopes`; server khác thấy sau ≤ 30 s).
  **Cắt quyền ghi khẩn cấp**: bỏ tích `ai_write` (hoặc Thu hồi key) — check của khách khác không bị ảnh hưởng.
- **Trang AI** (mặc định editor trở lên, chỉnh ở trang Phân quyền; số chưa xử lý hiện trên menu, tối đa "999+"): mỗi dòng là một (khóa, loại thông báo);
  AI gửi lại cùng đề xuất chỉ tăng `×N lần`. Nút: **Xác nhận** (giữ nguyên entry), **Gỡ** (`DeleteEntry`; AI không thêm
  lại khóa này), **Chuyển WHITELIST** (`UpdateEntry` status WHITELIST; từ đó entry là của admin). Mọi thao tác có audit
  `ai.ack` / `ai.removed` / `ai.whitelisted` (kèm `entry.delete` / `entry.update` của store). Gỡ/whitelist một entry đóng
  luôn các thông báo khác của entry đó. Đề xuất y hệt (khóa, loại, verdict) mà admin đã xử lý thì không báo lại.
- **"Của AI" nghĩa là gì**: `ai_entries.entry_updated_at` = `blacklist_entries.updated_at` ngay sau lần AI ghi. Admin sửa,
  import (upsert), đổi status hay tool nào khác làm `updated_at` đổi → entry thành của admin vĩnh viễn (AI chỉ còn thông
  báo). Lần ghi của AI kiểm tra lại điều kiện này dưới `FOR UPDATE` trong cùng transaction (`store.ErrConflict`), nên admin
  sửa đúng lúc AI đang gửi lô cũng không bị ghi đè. Bảng `blacklist_entries` không thêm cột/trigger nào.
- **Metric**: `vsf_ai_verdicts_total{result}` (`created`, `updated`, `skipped`, `invalid`, `error`). `invalid` tăng = AI
  gửi sai hợp đồng (báo team AI); `error` > 0 = DB lỗi khi ghi (log `ai create entry` / `ai update entry`); `created` tăng
  đột biến = AI đang chặn hàng loạt — xem /admin/ai, cắt `ai_write` nếu sai. 403 thiếu scope đếm ở
  `vsf_apikey_requests_total{status="forbidden_scope"}`.
- **Tải**: mỗi mục độc hại = 1 transaction + 1 audit (audit chain tuần tự hóa bằng advisory lock) + 1 message Pub/Sub; đo
  lô 1000 mục ~2 s với `AI_WRITE_WORKERS=4` (Postgres container cục bộ). Đường check đọc qua pool đọc/replica, không chờ
  khóa của lần ghi; ghi AI dùng pool riêng `AI_PG_MAX_CONNS` (mục 14.2). Muốn ghi nhanh hơn: tăng `AI_WRITE_WORKERS` cùng
`AI_PG_MAX_CONNS`.
- **Giới hạn đã biết**: (1) thông báo mã hóa bằng khóa dữ liệu hiện tại; `cmd/rekey` không viết lại `ai_notifications`,
  gỡ khóa cũ (`DATA_KEY_V<n>`) thì thông báo cũ hiện `[không giải mã được]` (entry không bị ảnh hưởng). (2) `cmd/rotate-pepper`
  không viết lại `value_hash`/`value_blind` của `ai_entries`/`ai_notifications`: sau khi xoay pepper, entry AI đã bị gỡ có
  thể bị AI thêm lại, và entry AI cũ bị coi là của admin (an toàn: AI không sửa được). (3) AI chặn một prefix nằm dưới
  WHITELIST rộng hơn (vd WHITELIST domain) thì entry vẫn được tạo nhưng không có hiệu lực (WHITELIST thắng), không có thông
  báo riêng. (4) Entry bị xóa ở trang Blacklist (không qua trang AI) thì thông báo cũ vẫn mở, hiện "đã gỡ" — bấm Xác nhận.

## 14. Tải: Redis production, pool ghi AI, chi phí URL, batch (U1, U3, U5, U6)

Bối cảnh và số đo: docs/SCALE_TEST.md mục 6.6.

### 14.1 Cấu hình Redis production (BẮT BUỘC)

Redis giữ cache check (`chk:*`, TTL `CACHE_TTL`), token bucket rate limit (`rl:*`) và quota ngày (`quota:*`), đồng thời là
kênh Pub/Sub. Cấu hình mặc định của `redis:7` là **không có `maxmemory`**: cache phình tới khi container hoặc máy hết RAM
và Redis bị **OOM-kill**. Lần đo ở 12k rps, container 128 MB chết sau ~16 phút. Khi đó rate limit và quota **fail-open**
(chỉ còn trần cục bộ theo instance của U2), cache mất, đồng bộ chuyển sang poll 1 s.

```
maxmemory <~70% RAM dành cho Redis>   # vd 256mb trong container 384 MB; tính: ~340 B/khóa cache,
                                      # 6.000 rps × 10% xuống DB × TTL 10 phút ≈ 360k khóa ≈ 120 MB
maxmemory-policy allkeys-lru
save ""            # tùy chọn: dữ liệu đều tái tạo được, không cần RDB/AOF
appendonly no
```

Vì sao `allkeys-lru` mà không phải `volatile-lru` hay `noeviction`:
- `noeviction`: Redis đầy thì mọi lệnh ghi trả lỗi OOM. Cache không ghi được và `INCRBY` của quota lỗi (quota fail-open).
- `volatile-lru` chỉ evict khóa có TTL. Mọi khóa của server đều có TTL nên trong thực tế gần như giống `allkeys-lru`,
  nhưng một khóa quota mất TTL (lệnh `EXPIRE` lỗi) sẽ không bao giờ bị evict. `allkeys-lru` đơn giản và không có ngoại lệ.
- Khóa rate limit bị evict: bucket được tạo lại **đầy** (= `burst`), nên key đó được thêm tối đa một burst. Điều này chỉ
  xảy ra khi key ít dùng (LRU giữ khóa nóng; key đang bị giới hạn luôn nóng). Khóa idle cũng tự hết hạn sau
  `burst/rps` giây, nên bị evict hay hết hạn đều cho cùng kết quả.
- Khóa quota bị evict: bộ đếm ngày của key về 0, key được dùng thêm tối đa một `daily_quota` trong ngày đó. Đây là rủi ro
  thật duy nhất. Nó chỉ xảy ra khi Redis thiếu bộ nhớ tới mức evict cả khóa đang được dùng, và cảnh báo bên dưới phải
  bắt được trước. Cần quota tuyệt đối thì dùng một Redis riêng cho `rl:*`/`quota:*`, với `maxmemory` dư lớn.

Compose trong `deploy/` đã đặt `--maxmemory ${REDIS_MAXMEMORY:-256mb} --maxmemory-policy allkeys-lru`. Redis managed
(ElastiCache, Memorystore…) thường chặn `CONFIG`: đặt trong parameter group. Server đọc cấu hình lúc khởi động và:
- log `redis memory misconfigured: ...` + `vsf_redis_eviction_configured 0` nếu thiếu `maxmemory`/policy không phải `allkeys-*`;
- `vsf_redis_eviction_configured -1` nếu không đọc được (`CONFIG` bị chặn): kiểm tra ở phía nhà cung cấp.

**Cảnh báo nên đặt** (Prometheus + redis_exporter):

| Cảnh báo | Điều kiện | Ý nghĩa / việc làm |
|---|---|---|
| Redis cấu hình thiếu | `vsf_redis_eviction_configured == 0` | sửa `maxmemory`/policy (xem trên) |
| Redis gần đầy | `redis_memory_used_bytes / redis_memory_max_bytes > 0.9` trong 10 phút | sắp evict mạnh, tăng `maxmemory` |
| Evict liên tục | `rate(redis_evicted_keys_total[5m]) > 100` | cache đang thiếu chỗ (hit giảm, tải DB tăng); khóa quota có thể bị evict |
| Redis bị kill/restart | `changes(redis_uptime_in_seconds[10m]) > 0` hoặc container `OOMKilled` | không được xảy ra khi đã đặt `maxmemory` |
| Rate limit/quota fail-open | `rate(vsf_ratelimit_backend_errors_total[1m]) > 0` hoặc `rate(vsf_quota_backend_errors_total[1m]) > 0` | Redis lỗi/đầy: giới hạn đang dựa vào trần cục bộ, quota không được trừ |
| Breaker Redis mở | `vsf_redis_breaker_open == 1` | Redis treo/chết (mục 6) |

Không có `redis_exporter` thì xem tay: `redis-cli info memory` (`used_memory`, `maxmemory`, `maxmemory_policy`) và
`redis-cli info stats | grep evicted_keys`.

### 14.2 Pool Postgres riêng cho ghi AI (`AI_PG_MAX_CONNS`)

`POST /v1/ai/verdicts` đọc và ghi qua một pool riêng tới primary (mặc định 4 kết nối). Pool này dùng cùng sealer, khóa
audit và Pub/Sub, ghi qua đúng các hàm store, nên change_log, audit và đồng bộ filter không đổi. Đường check không bao giờ
chờ kết nối vì AI. Tổng kết nối mỗi pod = `PG_MAX_CONNS + AI_PG_MAX_CONNS`, nên tính lại `max_connections`. Metric:
`vsf_db_ai_pool_in_use` (pool AI) và `vsf_db_pool_in_use` (pool chung). Giữ `AI_WRITE_WORKERS ≤ AI_PG_MAX_CONNS`: worker
dư chỉ xếp hàng chờ kết nối.

Mỗi mục AI có deadline riêng 10 s. Cả lô chỉ bắt đầu mục mới trong 40 s, mục còn lại trả `status=retry`. Trên Postgres
fsync=on, lô 1000 mục mất ~13 s (trước đây các mục cuối thành `error` vì cả lô chung một deadline 10 s). Nhiều `retry`
nghĩa là DB ghi chậm: kiểm tra Postgres, hoặc giảm cỡ lô.

### 14.3 Chi phí URL trong rate limit (U5) và trần batch (U6)

Công thức: README, mục "Rate limit và quota tính theo chi phí". Khách gửi URL thường thì không đổi gì. Key chuyên gửi URL
rất sâu/dài sẽ chạm `rps_limit` sớm hơn (429). Nếu đó là khách hợp lệ thì tăng `rps_limit`, đừng tắt cơ chế. Theo dõi
`rate(vsf_api_cost_units_total[5m]) / rate(vsf_api_items_total[5m])`: bình thường ≈ 1,0x; tăng đột biến thường là
traffic URL nhồi tầng.

`CHECK_BATCH_WORKERS` (mặc định 4 × số CPU, tối thiểu 16) là trần toàn pod số mục batch chạy đồng thời.
`vsf_check_batch_inflight` thường xuyên chạm trần và `vsf_check_batch_queued_total` tăng nhanh nghĩa là pod đang bão hòa
vì batch: thêm pod. Tăng trần không giúp gì vì CPU đã hết.

### 14.x Rate limit dùng chung (U2) và chuỗi audit song song (U4)

- **Rate limit (local token lease):** bucket theo key vẫn nằm trên Redis, dùng chung mọi pod. Mỗi pod thuê trước một lô L = min(rps_limit/10, 50) token bằng một lệnh và tiêu trong RAM (key có rps_limit < 10 hỏi Redis mỗi request). Quota ngày trừ cùng lệnh, không bao giờ vượt; lô hết hạn sau 1 s thì hoàn phần dư. Sai số: trong mọi cửa sổ W, số request được nhận ≤ burst + rps_limit·W + L × số pod. **Redis lỗi:** fail-open nhưng có trần cục bộ rps_limit/burst mỗi pod (không còn mở toang), quota bỏ qua; theo dõi `vsf_ratelimit_backend_errors_total`.
- **Tăng số chuỗi audit (`AUDIT_CHAIN_SHARDS`, 1..64, mặc định 1).** Nên đặt ≥ số transaction ghi đồng thời (PG_MAX_CONNS của pool ghi + AI_PG_MAX_CONNS), ví dụ 16. **Chỉ tăng khi MỌI pod đã chạy bản có migration 010**: pod bản cũ còn chạy sẽ nối sai và `/admin/audit/verify` báo đứt chuỗi 0 (báo động giả, không mất dữ liệu). Thứ tự: (1) deploy bản mới với mặc định 1; (2) xác nhận không còn pod cũ; (3) đặt `AUDIT_CHAIN_SHARDS=16` rồi rolling restart. Giảm/tăng về sau đều an toàn. `/admin/audit/verify` có thêm trường `chains`.


## 15. Sơ loại URL và hàng đợi cho bộ phận AI (`URL_RISK_ENABLED`)

Hợp đồng API: README, mục "Sơ loại URL và hàng đợi cho bộ phận AI".

- **Bật/tắt:** đặt `URL_RISK_ENABLED=true|false` rồi rolling restart. Tắt thì đường check như cũ, hàng đợi không nhận thêm; dòng cũ tự hết hạn. Cần migration 011 (tự chạy khi khởi động).
- **Không ảnh hưởng check:** check chỉ chấm điểm trên chuỗi và đẩy vào bộ đệm 10.000 mục trong RAM. Ghi DB do một goroutine mỗi pod, tối đa một lô 500 URL mỗi 2 s, dùng pool ghi AI (`AI_PG_MAX_CONNS`).
- **Metric:** `vsf_url_risk_total{level}`; `vsf_url_review_total{result}` với `queued`, `known` (đã có trong DB), `pulled`, `done`, `dropped_full`, `error`.
- **Cảnh báo nên đặt:** `dropped_full` tăng (bộ đệm đầy: quá nhiều URL đáng ngờ so với tốc độ ghi cố định 250 URL/s mỗi pod, hoặc DB ghi chậm; URL nguy hiểm được ghi trước); `error` tăng (không ghi được: URL của lô đó bị bỏ, check không bị ảnh hưởng); `queued` tăng mà `pulled` đứng yên (bộ phận AI không kéo).
- **Quá tải phía AI:** không cần làm gì, họ lấy mục ưu tiên cao trước; dòng thừa bị bỏ theo `URL_REVIEW_MAX_PENDING`, dòng cũ hết hạn theo `URL_REVIEW_TTL`. Giảm tải: đặt `URL_REVIEW_SAMPLE_RATE=0`.
- **Dữ liệu:** URL, mục tiêu chặn và lý do được mã hóa; giá trị tham số bị che trước khi lưu. URL chưa che chỉ nằm trong RAM tới lần ghi kế tiếp. `cmd/rekey`/`rotate-pepper` không viết lại bảng này (dòng tạm thời: dòng không giải mã được bị bỏ qua và tự hết hạn).
- **Giới hạn đã biết:** đoạn path không được che; URL whitelist vẫn có thể hiện cảnh báo `risk` (đường check không đọc DB cho URL không có trong filter) nhưng không được đưa vào hàng đợi; URL admin gõ ở "Check thử" cũng được tính như check thường; độ chính xác của luật trên dữ liệu thật chưa đo.


## 16. Kafka: nhật ký request và kênh cho bộ phận AI

Thiết kế: README, mục "Kafka: nhật ký request và kênh trao đổi với bộ phận AI".

- **Kafka chết hoặc chậm:** check không bị ảnh hưởng (đo: docs/data/kafka.txt, Kafka tạm dừng 40 s ở 3.000 rps: 0 lỗi, p99 ~1 ms). Sự kiện nhật ký Kafka chưa nhận được ghi ra đĩa (`spooled`, gauge `vsf_request_log_spool_bytes`) và tự gửi lại khi Kafka lên (`replayed`), thử lại mỗi 5 s, backoff tới 1 phút; đo: 120.627 sự kiện ghi đĩa, gửi lại hết, 0 mất. Chỉ bỏ khi đĩa vượt `REQUEST_LOG_SPOOL_MAX_MB` (`dropped_kafka`) hoặc bộ đệm RAM đầy (`dropped_buffer`). Kết luận của AI nằm chờ trên Kafka, Kafka lên lại thì consumer xử lý tiếp. Không cần làm gì trên server.
- **Postgres chết hoặc chậm:** writer nhật ký và consumer kết luận dừng ở lô hiện tại và thử lại (backoff tới 30 s), offset chưa commit nên không mất; `vsf_request_log_rows_total{result="db_error"}` tăng. Đường check dùng pool riêng nên không bị writer chiếm kết nối.
- **Metric nên cảnh báo:** `dropped_*` tăng liên tục (Kafka không nhận, hoặc bộ đệm quá nhỏ so với tải); consumer lag của group `vsf-request-log` và `vsf-ai-verdicts` tăng mãi (xem bằng `kafka-consumer-groups.sh --describe`); `vsf_kafka_ai_total{event="verdict_bad_token"}` tăng (AI gửi sai token: lỗi tích hợp hoặc bị giả mạo); `verdict_key_unusable` (key của AI bị thu hồi/hết hạn).
- **Cắt quyền ghi của AI ngay lập tức:** thu hồi API key `AI_KAFKA_API_KEY_ID` trên trang API keys. Lô kế tiếp trả `invalid` "ai api key is revoked" cho mọi kết luận, không ghi gì. Cấp lại: tạo key mới, đổi `AI_KAFKA_API_KEY_ID`, rolling restart.
- **Xác thực và quyền:** client hỗ trợ SASL (SCRAM-SHA-512/256, PLAIN chỉ cùng TLS) và TLS (`KAFKA_SASL_MECHANISM`, `KAFKA_USERNAME`, `KAFKA_PASSWORD`, `KAFKA_TLS`, `KAFKA_TLS_CA_FILE`). `APP_ENV=production` thiếu SASL hoặc TLS thì server **từ chối khởi động**. ACL cần có (y như `deploy/kafka/start.sh`, broker đặt `allow.everyone.if.no.acl.found=false`):
  - server: `Write` `check.requests`, `url.review.requests`, `url.review.results`; `Read` `check.requests`, `url.review.verdicts`; `Describe` các topic đó (+ `Create` nếu để `KAFKA_CREATE_TOPICS=true`, production nên tắt và tạo topic bằng tay); `Read` group `vsf-request-log`, `vsf-ai-verdicts`; `IdempotentWrite` trên cluster;
  - bộ phận AI: `Read` `url.review.requests`, `url.review.results`; `Write` `url.review.verdicts`; `Read` group tiền tố `ai-`; `IdempotentWrite` trên cluster. **Không** cấp gì khác.
- **Xoay mật khẩu Kafka:** `kafka-configs.sh --alter --entity-type users --entity-name <user> --add-config 'SCRAM-SHA-512=[password=...]'`, đổi `KAFKA_PASSWORD` rồi rolling restart (kết nối cũ đang mở vẫn chạy tới khi nối lại). Dev: xóa hai dòng `KAFKA_*_PASSWORD` trong `.env.local.bat` rồi chạy lại `start.bat`. Chứng chỉ dev hết hạn sau 2 năm: `go run ./cmd/devcert -force`, restart Kafka.
- **Kafka dev:** `deploy/kafka/server.properties` (listener SASL_SSL `localhost:9092` cho máy host, `kafka:19092` cho container; listener không đăng nhập chỉ nghe loopback **trong** container cho script khởi tạo). Kafka không lên (healthcheck chờ file `/tmp/vsf-kafka-ready`): `docker logs deploy-kafka-1`, thường do thiếu `KAFKA_SERVER_PASSWORD`/`KAFKA_AI_PASSWORD` hoặc thiếu `deploy/kafka/certs`.
- **Retention:** nhật ký trong Postgres giữ `REQUEST_LOG_RETENTION_DAYS` (mặc định 7) ngày lịch UTC; mỗi giờ mỗi pod tạo partition cho 2 ngày tới và xóa ngày cũ (idempotent). Trên Kafka: `check.requests` 24 h, `url.review.requests` 72 h, `verdicts`/`results` 7 ngày (đặt khi tạo topic; topic đã có thì giữ cấu hình cũ).
- **Dung lượng:** ~195 byte mỗi dòng gồm index (đo: docs/data/kafka.txt). 100M request/ngày ≈ 20 GB/ngày, ≈ 140 GB cho 7 ngày.
- **Tra cứu:** giá trị trong `check_requests` đã niêm phong; tìm mọi lượt check của một giá trị bằng `value_blind` (cùng cách tính với `blacklist_entries.value_blind`, match_type `exact`). `cmd/rekey`/`rotate-pepper` **không** viết lại bảng này: dòng cũ hơn lần xoay khóa không đọc được nữa và tự hết hạn sau 7 ngày.
- **Giới hạn đã biết:** at-least-once: Kafka giao lại một lô (pod chết hoặc Kafka gián đoạn đúng lúc commit) thì nhật ký trùng vài dòng (đo: 15 dòng thừa trên 210.037 sau 40 s Kafka dừng); kết luận của AI không bị ảnh hưởng vì idempotent. Pod bị **kill -9** trong lúc Kafka đang chết thì mất các sự kiện còn trong RAM (tối đa `REQUEST_LOG_BUFFER` + bộ đệm client Kafka); tắt bình thường (SIGTERM) thì chúng rơi xuống đĩa. Thư mục spool trong thư mục tạm của máy: pod Kubernetes khởi động lại sẽ mất nếu không gắn volume. Trang "Check thử" của admin không ghi vào nhật ký (chỉ `/v1/*`).


## 17. Bộ lọc 16 bit cho URL (`FILTER_FP_BITS`)

Số đo: docs/data/bloom-url.txt. Vì sao: dương giả tính theo **khóa**, mà một URL tra nhiều khóa (domain, từng tầng path).

**Bật theo 2 bước, đúng thứ tự.** Pod chạy bản code cũ không biết snapshot 16 bit và sẽ **đánh dấu nó là hỏng**.

1. Deploy bản code mới cho **mọi** pod, giữ `FILTER_FP_BITS=8` (mặc định). Kiểm tra mọi pod đã là bản mới.
2. Đặt `FILTER_FP_BITS=16` rồi rolling restart. Pod khởi động vẫn nạp snapshot 8 bit đang có (check không gián đoạn); leader thấy độ rộng khác cấu hình thì dựng snapshot 16 bit sau `FILTER_MIN_REBUILD_GAP`, mọi pod tự nạp. Theo dõi `vsf_filter_fingerprint_bits` = 16 trên mọi pod.

- **Chi phí:** RAM và dung lượng snapshot trong Postgres gấp đôi lớp cố định (đo 10M khóa: 11,3 → 22,5 MB; 100M entry ước tính ~113 → ~225 MB mỗi pod). Thời gian dựng gần như không đổi.
- **Quay lại 8 bit:** đặt `FILTER_FP_BITS=8`, rolling restart; leader dựng lại 8 bit.
- **Quay lại bản code cũ:** đặt `8` trước, chờ `vsf_filter_fingerprint_bits` = 8 trên mọi pod, **rồi mới** deploy bản cũ.
- Từ bản này, snapshot có định dạng mà code không biết được **bỏ qua** (không đánh dấu hỏng) nếu checksum còn đúng, nên các lần đổi định dạng sau an toàn hơn.
- Lớp delta (thay đổi sau snapshot) dùng 16 bit, 11 hàm băm ở cả hai chế độ (2 MB ở sức chứa tối thiểu, trước là 1,25 MB); không cần cờ vì không lưu vào snapshot.

---

## 18. Index tìm kiếm trang Blacklist (`SEARCH_INDEX_MAX_ROWS`)

Mỗi server giải mã giá trị vào RAM để tìm một phần (`vinfast`, `0901`) và tìm domain nhìn giống (`facebook` ra `fаcebооk.com`). `/v1/check` không dùng index.

- **Số đo (4 triệu dòng, máy dev):** dựng 8–14 giây sau khi khởi động; server từ khoảng 106 MB lên 430–600 MB RAM; mỗi lần tìm thường 20–150 ms, chuỗi rất ngắn như `a` khoảng 150–220 ms. Lúc dựng lại, RAM tạm giữ cả bản cũ và bản mới.
- **Trạng thái:** log `search index ready` (kèm `rows`, `took`). Trước dòng này trang Blacklist chỉ khớp chính xác và có ghi chú trên màn hình. `search index sync failed; retrying`: lỗi DB, bản đang có vẫn phục vụ.
- **Độ trễ:** thay đổi lẻ hiện sau khoảng 2 giây. Import quá 100.000 dòng: index chờ import xong (hoặc tối đa khoảng 5 phút) rồi dựng lại một lần.
- **Tắt hoặc giới hạn:** `SEARCH_INDEX_MAX_ROWS=0` tắt hẳn. Bảng lớn hơn giới hạn lúc dựng: log `search index disabled`, muốn bật lại phải tăng giới hạn và khởi động lại.
- **Bảo mật:** giá trị dạng rõ nằm trong RAM của tiến trình. Coi core dump, heap profile và swap của server là dữ liệu nhạy cảm.
- **Nhóm "nhìn giống":** chỉ xét host có punycode hoặc có chữ số 0/1, nên có thể ra vài domain vô hại. Đo trên 1 triệu domain giả tổng hợp: tìm theo tên thương hiệu ra 85,3%. Toàn bộ phần sót dùng `ϲ` (U+03F2): chuẩn hóa IDN đổi nó thành `σ`, không còn giống `c`.

---

## 19. Phân quyền theo vai trò (`/admin/permissions`)

- **Dùng:** admin tick hoặc bỏ tick từng quyền cho viewer/editor rồi Lưu. Bỏ quyền thì menu, nút ẩn đi và server trả 403. Có hiệu lực ngay trên mọi server.
- **Lưu ở đâu:** bảng `role_permissions` (migration 013, tự chạy khi khởi động). Bảng rỗng = mặc định. Mỗi lần lưu có audit `permissions.update`.
- **Cố định:** admin luôn có mọi quyền; Người dùng, Phân quyền, Live Inspector và kiểm tra chuỗi audit chỉ dành cho admin.
- **Về mặc định:** nút "Về mặc định" trên trang, hoặc `DELETE FROM role_permissions;`.
- **Rolling deploy:** server bản cũ không biết bảng này và vẫn dùng quyền mặc định. Chỉ siết quyền sau khi mọi server đã lên bản mới.
