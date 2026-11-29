# redis-from-scratch

Redis를 Go로 직접 구현하며 내부 동작을 이해하는 학습 프로젝트.

- 호환 목표: `redis-cli`, `redis-benchmark` 접속 (RESP2)

## 구조

설계의 5개 레이어와 패키지가 1:1로 대응한다. 의존 방향은 `network → protocol → command → store → persist` 단방향.

| 패키지 | 역할 |
|--------|------|
| `cmd/server` | 서버 진입점 |
| `internal/network` | TCP 서버, (추후) event loop |
| `internal/protocol` | RESP2 parser / writer |
| `internal/command` | command table, dispatcher |
| `internal/store` | DB, object 타입, expiry |
| `internal/persist` | RDB, AOF |

## 개발

```
make build   # go build ./...
make test    # go test -race ./...
make bench   # go test -bench=. -benchmem ./...
```

## 진행 현황

| Phase | 작업 | 상태 |
|-------|------|------|
| 0 | 프로젝트 셋업 (모듈, 패키지 뼈대, Makefile) | ✅ 완료 |
| 1-1 | RESP2 파서 (부분 수신 처리, 프로토콜 에러 구분) | ✅ 완료 |
| 1-2 | RESP writer (parser와 round-trip 검증) | ✅ 완료 |
| 1-3 | TCP 서버 (conn당 goroutine) + 단일 executor | ✅ 완료 |
| 1-4 ~ 1-5 | command table / dispatcher, in-memory store | ✅ 완료 |
| 2-1 | String 보강 (`INCR/DECR/APPEND/MGET/MSET/SETNX`, 정수 오버플로 에러 테스트) | ✅ 완료 |
| 2-2 | List 기초 (`LPUSH/RPUSH/LPOP/RPOP(count 포함)/LLEN/LRANGE`), WRONGTYPE | ✅ 완료 |
| 2-3 | Hash (`HSET/HGET/HDEL/HGETALL/HLEN`), WRONGTYPE | ✅ 완료 |
| 2-4 | Set (`SADD/SREM/SMEMBERS/SISMEMBER/SINTER`), WRONGTYPE | ✅ 완료 |
| 2-5 | ZSet (`ZADD/ZSCORE/ZRANGE/ZRANGEBYSCORE/ZREM`), Skip List + dict 이중 구조 | ✅ 완료 |
| 3 ~ 7 | TTL, RDB/AOF, 심화 기능, event loop 교체, 인코딩 최적화 | ⏳ 예정 |

### Phase 1 완료 기준 검증 결과 (2026-11-01, redis-server 8.10.3 대조)

- `redis-cli -p <port>`로 `SET k v` → `GET k` 동작.
- 같은 명령 25개를 우리 서버와 실제 `redis-server`에 보내 응답 비교: **23개 일치, 2개 차이**(아래 "실제 Redis와의 차이").
- `redis-benchmark -t set,get -q -n 200000` 에러 없이 완주 (`-P 16` 포함). 단일 실행 수치이며 반복 측정은 아님:

  | 조건 | 우리 서버 (GET) | 실제 Redis (GET) | 비율 |
  |------|----------------|------------------|------|
  | 기본 (c=50, P=1) | 약 15.9만 rps | 약 21.2만 rps | 약 75% |
  | `-P 16` | 약 87.7만 rps | 약 263만 rps | 약 33% |

  파이프라인 이득이 우리는 약 5.5배, Redis는 약 12배다. 명령마다 연결 goroutine ↔ executor 전환이 2번 일어나기 때문이라고 **추정**하지만 프로파일링은 하지 않았다(⚠️ 확인 필요, Phase 5-1).

### 실제 Redis와의 차이

- `SET key value`만 지원한다. `EX`/`PX`/`NX`/`XX` 옵션이 붙으면 Redis는 `-ERR syntax error`지만 우리는 `-ERR wrong number of arguments`다 (Phase 3에서 해소).
- 알 수 없는 명령의 에러 메시지는 Redis와 같은 형식이다(인자가 없으면 `, with args beginning with:` 생략, 에코하는 입력은 128바이트 제한).

### 2-2 완료 검증 (2026-11-09, redis-server 8.10.3 대조)

- List/String 타입 충돌 포함 49개 명령(음수 인덱스·범위 클램핑·count 경계·WRONGTYPE·arity 에러)을 우리 서버와 실제 `redis-server`에 보내 응답 비교: **전부 일치**.
- List는 `[][]byte`이며 제자리 수정을 하지 않는다: `LPUSH`는 매번 새 슬라이스(O(n)), `RPUSH`는 `append`, `LPOP`/`RPOP`은 재슬라이싱. 비게 되면 키를 삭제한다.
- **알려진 제한**: `LPOP` 재슬라이싱은 backing array가 앞쪽 원소를 계속 붙잡는다(메모리 반납 안 됨). 양방향 연결 리스트/quicklist 전환은 Phase 5 이후.
- **Hash / Set (`internal/command/hash.go`, `set.go`)**: `map[string][]byte` / `map[string]struct{}`를 직접 뮤테이트한다. 비게 된 컬렉션은 키 삭제. `HGETALL`·`SMEMBERS`·`SINTER` 결과 순서는 Go 맵 순서에 의존(비결정적).
- **ZSet (`internal/store/zset.go`, `internal/command/zset.go`)**: dict(`map[string]float64`)와 Skip List의 이중 구조. dict는 `ZSCORE` O(1), Skip List는 `ZRANGE`/`ZRANGEBYSCORE` O(log N)를 담당한다. Skip List 최대 32레벨, 레벨업 확률 0.25. span 필드로 rank 기반 접근(`ZRANGE`)을 O(log N)에 지원한다. 점수 직렬화(`formatScore`)는 Redis 규칙을 따른다: int64 범위의 정수값은 정수로(`1e18` → `1000000000000000000`), 그 외는 최단 자릿수에 `1e+19`/`1.2345e-6` 형태, `+inf`/`-inf`는 `"inf"`/`"-inf"`. `%.17g`는 `0.1`을 `0.10000000000000001`로 내므로 쓰지 않는다.
- `WRONGTYPE`은 `errWrongType()` 하나로 공유한다(`internal/command/dispatcher.go`). `MGET`은 Redis처럼 String이 아닌 키를 nil로 응답한다.

### 2-3 ~ 2-5 완료 검증 (2026-11-15)

- Hash(5개), Set(5개), ZSet(5개) 명령을 단위 테스트로 검증. 타입 충돌·arity 오류·경계값 포함.
- ZSet은 Skip List + dict 이중 구조. 무작위 500개 삽입 후 `ZRANGE 0 -1` 결과가 (score ASC, member LEX) 순으로 정렬됨을 property test로 확인.
- **지원 범위**: `ZRANGE`는 순위 범위와 `WITHSCORES`, `ZRANGEBYSCORE`는 `WITHSCORES`와 `LIMIT offset count`(순서 무관). `ZRANGE`의 `BYSCORE/REV/LIMIT`, `ZADD`의 `NX/XX/GT/LT/CH/INCR`은 미지원이며 `-ERR syntax error`를 낸다.
- **`ZADD`는 선검증**: 모든 점수를 검증한 뒤에 반영하므로 뒤쪽 점수가 잘못돼도 앞쪽 쌍이 적용되지 않는다. 쌍이 맞지 않으면 `syntax error`.
- **실제 Redis 대조 (2026-11-29, redis-server 8.10.3)**: Hash/Set/ZSet과 타입 충돌·arity·옵션 에러·점수 표기를 포함한 명령 83개를 우리 서버와 실제 `redis-server`에 보내 응답 비교: **전부 일치**. 순서가 비결정적인 `HGETALL`/`SMEMBERS`/`SINTER`는 정렬해서 비교했다.
- `HGETALL`/`SMEMBERS`/`SINTER` 반환 순서는 Go 맵 순서에 따라 비결정적 (Phase 7의 listpack/intset 도입 전까지 유지).

### 다음에 이어서 할 작업: Phase 3 — TTL / Expiry

구현 계획서: `docs/2026-10-25-redis-implementation-plan.md` Phase 3 참고.

#### 작업 목록

| # | 작업 | 완료 기준 |
|---|------|-----------|
| 3-1 | ✅ `store.DB`에 `expires map[string]int64` 추가 (만료 시각, Unix ms) | — |
| 3-2 | `EXPIRE/PEXPIRE/EXPIREAT/PEXPIREAT` — 키에 만료 시각 설정 | 반환값 (0: 키 없음, 1: 설정됨) |
| 3-3 | `TTL/PTTL` — 남은 시간 반환 (-1: TTL 없음, -2: 키 없음) | Redis 규격 일치 |
| 3-4 | `PERSIST` — TTL 제거 | 반환값 (0: TTL 없었음, 1: 제거됨) |
| 3-5 | `SET key value EX sec \| PX ms \| NX \| XX` 옵션 지원 | Phase 1 "차이" 해소 |
| 3-6 | **Lazy expiry**: 모든 키 접근 경로에 만료 검사 삽입 (`db.Get` 래핑) | `Clock` 인터페이스 주입으로 sleep 없이 테스트 |
| 3-7 | **Periodic active expiry**: 100ms 주기, 샘플 20개, 25% 초과 시 반복 | 접근 없는 만료 키가 일정 시간 후 메모리에서 제거 |
| 3-8 | active expiry 시간 상한 — executor를 독점하지 않도록 | 만료 키 100만 개 상황에서 명령 응답 지연 허용 범위 내 |

#### 3-1 구현 메모

- `DB`에 `SetExpire(key, atMs)`(키가 없으면 false), `ExpireAt(key)`, `Persist(key)`를 추가했다(`internal/store/db.go`). 아직 시계를 읽는 곳이 없어 **어떤 키도 만료되지 않는다**(lazy expiry는 3-6).
- `expires`에는 `data`에 있는 키만 들어간다: 없는 키에 `SetExpire`하면 아무것도 남기지 않고, `Delete`/`Set`이 항목을 지워 같은 이름으로 다시 만든 키가 옛 TTL을 물려받지 않는다.

#### 핵심 설계 포인트

- **`Clock` 인터페이스** (`store` 패키지): `Now() int64` (Unix ms 반환). 실제 구현은 `time.Now().UnixMilli()`, 테스트용은 가짜 시계를 주입해 sleep 없이 만료 검사 가능.
- **lazy expiry 삽입 위치**: 키 접근은 `store.DB`의 `Get/Exists/Delete/Set`뿐이다(명령 코드는 `db.data`를 직접 보지 않음). `EXISTS`/`SETNX`는 `db.Exists`를 쓰므로 `Get`뿐 아니라 `Exists`에도 같은 검사가 필요하다. 만료된 키는 `Get` 시점에 삭제 후 "키 없음"으로 반환.
- **`db.Set` / `db.Replace` (3-1에서 분리 완료)**: `Set`은 `SET` 의미로 값을 바꾸고 TTL을 지운다(`SET`/`MSET`/키 신규 생성). `Replace`는 값만 바꾸고 TTL을 유지한다(`INCR`/`DECR`/`APPEND`/`LPUSH`/`RPUSH`/`LPOP`/`RPOP`). `Delete`는 TTL도 지운다. 컬렉션 명령(`HSET`/`SADD`/`ZADD`)은 기존 컬렉션을 제자리 수정하므로 TTL에 영향이 없다. 어느 명령이 TTL을 유지·제거하는지는 `internal/command/ttl_keep_test.go`가 DB에 TTL을 직접 심어 검증한다(`EXPIRE` 명령은 3-2에서 추가).
- **active expiry 루프**: `Server.execute()`(`internal/network/server.go`)는 `reqs` 채널만 받는 `for range` 루프라 주기 작업을 끼울 자리가 없다. `select`에 `time.Ticker` case를 추가하는 등의 결정이 필요하다(DB는 락이 없어 다른 goroutine에서 건드리면 안 됨). 단일 executor goroutine에서 돌기 때문에 한 번의 샘플링에 시간 예산(예: 25ms)을 두고 초과하면 다음 tick으로 넘겨야 한다.
- **`SET EX/PX/NX/XX`**: 현재 `set` arity가 3(고정)이므로 -3으로 완화하고, 옵션 파싱 추가. `NX`는 키 없을 때만 설정, `XX`는 키 있을 때만 설정, `GET` 옵션은 Phase 3 범위 제외.

### 구현 메모

- **파서 (`internal/protocol/parser.go`)**: `Parse(buf)`는 메시지가 덜 도착했으면 `ErrIncomplete`와 `consumed=0`을 반환한다. 호출자는 버퍼를 그대로 두고 더 읽으면 된다(Redis의 query buffer 역할). 잘못된 입력은 `*ProtocolError`로 구분한다.
- **writer (`internal/protocol/writer.go`)**: `Append(dst, v)`는 호출자 버퍼에 이어 붙인다. 여러 응답을 한 버퍼에 모아 한 번에 write하는 pipeline 응답 flush의 기반이다.
- **서버 (`internal/network/server.go`)**: 연결마다 goroutine이 읽기·파싱을 맡고, 명령 실행은 서버당 하나인 executor goroutine이 채널로 받아 직렬화한다. 한 번에 읽은 명령들의 응답은 모아서 write 한 번으로 보낸다. `network`는 `Handler` 인터페이스에만 의존한다(실제 구현은 1-4).
- **종료 순서**: `Close()` → listener/연결 닫기 → 연결 goroutine 종료 대기 → 요청 채널 close → executor 종료 대기.
- **알려진 제한**: inline command(평문 명령) 미지원, 불완전한 큰 요청(큰 bulk·큰 array)을 조각으로 받을 때 매번 처음부터 재파싱(O(n²), 20만 원소 array를 16KB씩 받으면 한 번에 파싱할 때의 약 60배 측정).
- **중첩 깊이 제한**: 파서는 array 중첩을 `maxNestingDepth`(32)까지만 허용한다. 제한이 없으면 `*1\r\n` 반복 입력으로 goroutine 스택 한도를 넘어 recover 불가능한 fatal error 로 프로세스가 죽는다.
- **query buffer 상한**: 연결당 미완성으로 남은 query가 `defaultQueryLimit`(1GB, Redis `client-query-buffer-limit`과 동일)을 넘으면 `-ERR` 응답 후 연결을 끊는다(완결된 명령에는 적용되지 않음). 처리 후 cap이 `idleQueryCap`(64KB)보다 큰 버퍼가 거의 비면(남은 길이 ≤ cap/4) 새 슬라이스로 교체해 메모리를 반납한다(`compactQuery`).
- **⚠️ 확인 필요**: 에러 응답 직후 `return`으로 연결을 닫을 때, 수신 버퍼에 읽지 않은 데이터가 남아 있으면 TCP RST가 나가 클라이언트가 에러 응답을 못 읽을 수 있다(미재현).
- 상세 분석: [`docs/summary/20261025-server-close-and-query-buffer-summary.md`](docs/summary/20261025-server-close-and-query-buffer-summary.md)
