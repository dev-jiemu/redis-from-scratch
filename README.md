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
| 3 | TTL / Expiry (`EXPIRE` 계열, `TTL/PTTL`, `PERSIST`, `SET EX/PX/NX/XX`, lazy + active expiry) | ✅ 완료 |
| 4-1 | AOF: 쓰기 명령 RESP append, 시작 시 재생 | ✅ 완료 |
| 4-2 | `-appendfsync always\|everysec\|no` fsync 정책 | ✅ 완료 |
| 4-3 | AOF 말단 손상(잘린 명령) 복구 | ✅ 완료 |
| 4-4 | 만료를 절대 시각(`PEXPIREAT`/`SET ... PXAT`)으로 기록 | ✅ 완료 |
| 4-5 ~ 4-9 | rewrite, RDB | ⏳ 예정 |
| 5 ~ 7 | 심화 기능, event loop 교체, 인코딩 최적화 | ⏳ 예정 |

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

- `SET`의 `GET`/`EXAT`/`PXAT`/`KEEPTTL` 옵션은 미지원이며 `-ERR syntax error`를 낸다(`EX`/`PX`/`NX`/`XX`는 3-5에서 해소).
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

### Phase 3 — TTL / Expiry (완료)

구현 계획서: `docs/2026-10-25-redis-implementation-plan.md` Phase 3 참고.

#### 작업 목록

| # | 작업 | 완료 기준 |
|---|------|-----------|
| 3-1 | ✅ `store.DB`에 `expires map[string]int64` 추가 (만료 시각, Unix ms) | — |
| 3-2 | ✅ `EXPIRE/PEXPIRE/EXPIREAT/PEXPIREAT` — 키에 만료 시각 설정 | 반환값 (0: 키 없음, 1: 설정됨) |
| 3-3 | ✅ `TTL/PTTL` — 남은 시간 반환 (-1: TTL 없음, -2: 키 없음) | Redis 규격 일치 |
| 3-4 | ✅ `PERSIST` — TTL 제거 | 반환값 (0: TTL 없었음, 1: 제거됨) |
| 3-5 | ✅ `SET key value EX sec \| PX ms \| NX \| XX` 옵션 지원 | Phase 1 "차이" 해소 |
| 3-6 | ✅ **Lazy expiry**: 모든 키 접근 경로에 만료 검사 삽입 (`db.Get` 래핑) | `Clock` 인터페이스 주입으로 sleep 없이 테스트 |
| 3-7 | ✅ **Periodic active expiry**: 100ms 주기, 샘플 20개, 25% 초과 시 반복 | 접근 없는 만료 키가 일정 시간 후 메모리에서 제거 |
| 3-8 | ✅ active expiry 시간 상한 — executor를 독점하지 않도록 | 만료 키 100만 개 상황에서 명령 응답 지연 허용 범위 내 |

#### 3-1 구현 메모

- `DB`에 `SetExpire(key, atMs)`(키가 없으면 false), `ExpireAt(key)`, `Persist(key)`를 추가했다(`internal/store/db.go`). (만료 검사는 3-6에서 추가됐다.)
- `expires`에는 `data`에 있는 키만 들어간다: 없는 키에 `SetExpire`하면 아무것도 남기지 않고, `Delete`/`Set`이 항목을 지워 같은 이름으로 다시 만든 키가 옛 TTL을 물려받지 않는다.

#### 3-2 구현 메모

- `internal/command/ttl.go`의 `setExpire` 하나가 4개 명령을 처리한다(단위 1000/1 × 상대/절대). 상대 시각에 현재 시각이 필요해 **`store.Clock`과 `DB.Now()`, `store.NewWithClock`을 3-6보다 먼저 최소 형태로 도입**했다. `Get`/`Exists`의 만료 검사는 3-6에서 추가했다.
- Redis 규칙: 정수가 아니면 `value is not an integer or out of range`, `초×1000` 또는 `now+ms` 오버플로는 `invalid expire time in '<cmd>' command`(둘 다 키 존재 검사보다 먼저). 이미 지난 시각(0·음수 포함)은 TTL을 심지 않고 키를 삭제하며 `1`을 반환한다.
- **미지원**: `NX/XX/GT/LT` 옵션은 `-ERR syntax error`를 낸다(Redis는 허용). 실제 `redis-server` 대조는 아직 하지 않았다(⚠️ 확인 필요).

#### 3-3 구현 메모

- `remainingTTL`(`internal/command/ttl.go`) 하나가 `TTL`/`PTTL`을 처리한다: 키 없음 `-2`, TTL 없음 `-1`. `TTL`은 Redis처럼 반올림(`(ms+500)/1000`)이라 1499ms는 `1`, 1500ms는 `2`, 499ms는 `0`이다.
- 3-6 이전에는 시간이 지난 키가 남아 남은 시간이 음수일 수 있어 `0`으로 보정했으나, lazy expiry 도입 후 만료 키는 `-2`가 되므로 이 보정은 제거했다. 만료 밀리초 당일에는 `0`이 나온다.

#### 3-4 구현 메모

- `persist`(`internal/command/ttl.go`)는 `db.Persist`에 위임한다. 키가 없거나 TTL이 없으면 `0`, 제거했으면 `1`. 키와 값은 그대로 남는다.

#### 3-5 구현 메모

- `set`(`internal/command/dispatcher.go`)의 arity를 `-3`으로 완화하고 `NX|XX`, `EX|PX` 옵션을 파싱한다(대소문자 무관). Redis처럼 **옵션 전체를 먼저 검사**해 구문 오류가 숫자 오류보다 앞선다: `NX`+`XX`, `EX`+`PX`, 값 없는 `EX`, 알 수 없는 옵션은 `syntax error`. 같은 옵션을 반복하면(`EX 10 EX 20`) 마지막 값이 적용된다.
- 이후 `EX`/`PX` 값 검증: 정수가 아니면 `value is not an integer or out of range`, 0 이하·곱셈 오버플로·`now+ms` 오버플로는 `invalid expire time in 'set' command`. 조건(`NX`/`XX`)이 맞지 않으면 null bulk를 내고 값·TTL을 바꾸지 않는다. 이 검증은 조건 검사보다 앞이라 `NX`에 막힐 키라도 잘못된 `EX`는 에러다.
- 성공 시 `db.Set`(TTL 제거) 후 `SetExpire`. 이 정책으로 `SET k v`는 옛 TTL을 지우고 `SET k v EX n`은 새 TTL로 교체한다.
- `SET k v extra`는 이제 arity 에러가 아니라 `syntax error`다(Redis와 동일). `dispatcher_test.go`의 arity 케이스를 옮겼다.

#### 3-6 구현 메모

- `store.DB.expireIfNeeded(key)`(`internal/store/db.go`)가 만료된 키를 `data`/`expires`에서 지운다. `Get`/`Exists`/`Delete`/`Replace`/`SetExpire`/`ExpireAt`/`Persist`가 모두 첫 줄에서 호출하므로 명령 코드는 만료를 신경 쓰지 않는다(명령은 `db.data`를 직접 보지 않는다). `Set`은 덮어쓰며 TTL도 지우므로 호출하지 않는다.
- **만료 판정은 Redis와 같이 `now > at`**: 만료 시각의 그 밀리초 동안은 아직 살아 있다. 반면 `EXPIRE`/`SET EX`가 이미 지난 시각(`at <= now`)을 받으면 키를 즉시 삭제하거나 거부한다.
- `Delete`/`Persist`/`SetExpire`가 만료 검사를 먼저 하므로 만료된 키에 대해 `DEL`은 `0`, `EXPIRE`/`PERSIST`는 `0`, `SETNX`/`SET NX`는 성공한다. `Replace`도 먼저 검사해서 `INCR`/`LPUSH` 등이 만료 키 위에 새로 만든 키가 옛 TTL을 물려받지 않는다.
- `Len()`은 아직 지워지지 않은 만료 키를 포함한다(Redis `DBSIZE`도 마찬가지). 접근하지 않는 만료 키는 3-7 active expiry가 지운다.
- 테스트: `store`의 `TestDB_LazyExpiry`(메서드별 경계 시각 `now==at` 생존 / `now==at+1` 소멸), `command`의 `TestExpiry_LazyThroughCommands`(명령 16종). 기존 TTL 테스트는 실제 시계 아래서 `at=1000` 같은 과거 시각이 즉시 만료되므로 가짜 시계로 바꿨다.

#### 3-7 구현 메모

- **샘플링 (`store.DB.ActiveExpireCycle`, `internal/store/db.go`)**: TTL이 있는 키(`expires`)에서 최대 20개를 골라 만료된 것을 지우고, 표본의 25% 초과가 만료였으면 다시 샘플링한다(Redis `ACTIVE_EXPIRE_CYCLE_KEYS_PER_LOOP`/`ACCEPTABLE_STALE`와 같은 값). 반복할 때마다 최소 1개가 지워져 반드시 끝난다. 반환값은 삭제한 키 수.
- **표본은 Go 맵 순회**: 맵 range는 임의 위치에서 시작하므로 호출마다 다른 키를 보지만, 같은 버킷의 키들은 독립 표본이 아니라 Redis의 `dictGetSomeKeys`보다 거칠다.
- **주기 작업 자리 (`internal/network/server.go`)**: `Handler`가 선택 인터페이스 `network.Cron`(`Cron()`)을 구현하면 `execute()`가 `select`로 요청과 100ms `Ticker`를 함께 기다린다(Redis hz 10). 구현하지 않으면 `tick`이 nil 채널이라 기존 동작 그대로다. Cron은 명령과 **같은 executor goroutine**에서 실행돼 DB에 락이 필요 없고, `Close()`로 `reqs`가 닫히면 ticker도 멈춘다. panic은 `handle`과 같이 recover한다. `command.Dispatcher.Cron()`이 `ActiveExpireCycle`을 호출한다.
- 시간 상한은 3-8에서 추가했다(아래).
- 테스트: `store`의 `TestDB_ActiveExpireCycle`(접근 없는 만료 키 제거, 살아 있는 키·TTL 없는 키 보존, 경계 밀리초, 25% 이하 표본이 반복 호출로 모두 제거됨), `network`의 `cron_test.go`(Handle과 Cron이 락 없는 공유 변수를 만져도 `-race`가 통과해 같은 goroutine임을 확인, Cron panic 복구, Cron 미구현 핸들러), `command`의 `TestDispatcher_CronRemovesUnaccessedExpiredKeys`.

#### 3-8 구현 메모

- `ActiveExpireCycle(budget time.Duration)`은 pass(샘플 20개)마다 `time.Now()` 기준 경과 시간을 확인하고 예산을 넘기면 만료 키가 남아 있어도 멈춘다. 남은 키는 다음 Cron(100ms 뒤)이 이어받는다. 최소 1 pass는 항상 돌고(`budget=0`이면 정확히 1 pass), 예산 초과는 최대 1 pass(20개) 분량이다. 예산 측정은 가짜 `Clock`이 아니라 실제 시간이라 테스트용으로 예산을 인자로 받는다. `Dispatcher.Cron`의 예산은 25ms(`activeExpireBudget`, 100ms 주기의 25% = Redis와 같은 CPU 비율)다.
- **측정 (2026-12, 단일 실행, 만료 키 100만 개, Mac)**: 상한 없이 한 번에 지우면 약 313ms(`-race` 362ms) 동안 executor를 점유한다. 예산 25ms에서는 14번의 cycle로 나눠 지우고 **최악의 cycle이 25.8ms**였다(`TestDB_ActiveExpireCycle_MillionKeysLatency`, `-short`에서는 건너뜀). 명령은 executor에서 직렬 실행되므로 명령이 Cron 때문에 기다리는 최대 시간이 한 cycle 길이다. 명령 응답 지연을 서버 끝에서 끝까지(redis-benchmark 등) 재지는 않았다(⚠️ 확인 필요).
- 비용: 100만 개가 모두 지워지기까지 약 14 cycle × 100ms ≈ 1.4초 걸린다. 그동안은 lazy expiry가 접근하는 키를 먼저 처리하므로 만료된 값이 읽히지는 않는다.

#### Phase 3 실제 Redis 대조 (2026-12-06, redis-server 8.10.3)

- 같은 명령 시나리오 165개를 우리 서버와 실제 `redis-server`에 RESP 원문 바이트로 보내 모든 응답을 비교했다: **148개 일치, 17개 차이**. 대상은 `EXPIRE/PEXPIRE/EXPIREAT/PEXPIREAT`(경계값·오버플로·과거 시각·타입별), `TTL/PTTL`(반올림), `PERSIST`, `SET` 옵션 조합·에러 우선순위, 명령별 TTL 유지/제거, 실제 시간으로 대기하는 lazy expiry(`PX 100` 후 250ms sleep 뒤 `GET/EXISTS/TTL/DEL/EXPIRE/PERSIST/SETNX/SET NX·XX/INCR/APPEND/LPUSH/HSET/ZADD/SADD/MGET`).
- **대조로 찾아 고친 버그**: Go `strconv.ParseInt`는 `+10`, `010`, `-0`, `00`을 받지만 Redis(`string2ll`)는 `value is not an integer or out of range`다. 새 명령(`EXPIRE` 계열, `SET EX/PX`)은 `parseStrictInt`(`internal/command/dispatcher.go`)로 Redis와 같게 맞췄다.
- **남은 차이 17개 (모두 알고 있는 것)**:
  - 미지원 옵션 13개: `EXPIRE/PEXPIRE`의 `NX/XX/GT/LT`(Redis는 동작, 우리는 `syntax error`; 알 수 없는 옵션은 Redis가 `Unsupported option FOO`), `SET`의 `GET/KEEPTTL/EXAT/PXAT`.
  - `SET`의 `EX/PX` 오버플로 4개: `SET k v PX 9223372036854775807`이나 `EX 9223372036854775`는 Redis가 `OK`를 내고 키가 곧바로 사라진다(`now+ms`가 오버플로해 과거 시각이 되는 것으로 보인다). 같은 값을 `PEXPIRE`에는 Redis도 `invalid expire time`을 낸다. 우리는 `SET`에서도 `invalid expire time`을 내는 쪽이 낫다고 보고 맞추지 않았다.
- **⚠️ 이 대조가 다루지 않은 것**: active expiry(접근 없는 만료 키의 제거)는 우리 서버에 `DBSIZE`/`INFO`가 없어 외부에서 관찰하지 못했고 단위 테스트로만 검증했다. 명령 응답 지연의 끝에서 끝까지 측정도 하지 않았다.
- **정수 파싱 통일 (2026-12-06)**: 기존 명령도 `parseStrictInt`(`internal/command/dispatcher.go`)로 바꿨다: `INCR/DECR`의 저장값, `LRANGE`/`ZRANGE` 인덱스, `LPOP/RPOP` count, `ZRANGEBYSCORE LIMIT`. 6개 명령 × 15개 입력(`+5`·`010`·`-0`·공백·int64 경계·빈 문자열 등) 90개 시나리오를 실제 `redis-server`와 대조해 **전부 일치**했다. 점수(`ZADD`, `ZRANGEBYSCORE` 경계)는 정수가 아니라 실수 파싱이라 이번 범위에서 제외했고 별도 대조가 필요하다(⚠️ 확인 필요). RESP 길이 헤더(`protocol/parser.go`)의 `ParseInt`도 대상이 아니다.

#### 핵심 설계 포인트

- **`Clock` 인터페이스** (`store` 패키지): `Now() int64` (Unix ms 반환). 실제 구현은 `time.Now().UnixMilli()`, 테스트용은 가짜 시계를 주입해 sleep 없이 만료 검사 가능.
- **lazy expiry 삽입 위치**: 키 접근은 `store.DB`의 `Get/Exists/Delete/Set`뿐이다(명령 코드는 `db.data`를 직접 보지 않음). `EXISTS`/`SETNX`는 `db.Exists`를 쓰므로 `Get`뿐 아니라 `Exists`에도 같은 검사가 필요하다. 만료된 키는 `Get` 시점에 삭제 후 "키 없음"으로 반환.
- **`db.Set` / `db.Replace` (3-1에서 분리 완료)**: `Set`은 `SET` 의미로 값을 바꾸고 TTL을 지운다(`SET`/`MSET`/키 신규 생성). `Replace`는 값만 바꾸고 TTL을 유지한다(`INCR`/`DECR`/`APPEND`/`LPUSH`/`RPUSH`/`LPOP`/`RPOP`). `Delete`는 TTL도 지운다. 컬렉션 명령(`HSET`/`SADD`/`ZADD`)은 기존 컬렉션을 제자리 수정하므로 TTL에 영향이 없다. 어느 명령이 TTL을 유지·제거하는지는 `internal/command/ttl_keep_test.go`가 DB에 TTL을 직접 심어 검증한다(`EXPIRE` 명령은 3-2에서 추가).
- **active expiry 루프**: `Server.execute()`(`internal/network/server.go`)는 `reqs` 채널만 받는 `for range` 루프라 주기 작업을 끼울 자리가 없다. `select`에 `time.Ticker` case를 추가하는 등의 결정이 필요하다(DB는 락이 없어 다른 goroutine에서 건드리면 안 됨). 단일 executor goroutine에서 돌기 때문에 한 번의 샘플링에 시간 예산(예: 25ms)을 두고 초과하면 다음 tick으로 넘겨야 한다.
- **`SET EX/PX/NX/XX`**: 현재 `set` arity가 3(고정)이므로 -3으로 완화하고, 옵션 파싱 추가. `NX`는 키 없을 때만 설정, `XX`는 키 있을 때만 설정, `GET` 옵션은 Phase 3 범위 제외.

### 다음에 이어서 할 작업: Phase 4-A — AOF

구현 계획서: `docs/2026-10-25-redis-implementation-plan.md` Phase 4 참고. 4-1 완료, 남은 작업은 4-2 `appendfsync` 정책(`always`/`everysec`/`no`) ✅ → 4-3 말단 손상 처리 ✅ → 4-4 만료를 `PEXPIREAT` 절대 시각으로 기록 ✅ → 4-5 `BGREWRITEAOF`.

#### 4-5 진행 계획 (미착수, 방향 메모)

4-4를 검토한 뒤 이어서 진행한다. 아래는 아직 확정이 아니라 제안이다. 계획서(`docs/2026-10-25-redis-implementation-plan.md`)의 4-5는 "`BGREWRITEAOF`: 현재 DB를 최소 명령으로 재생성, 진행 중 쓰기는 rewrite 버퍼에 누적 후 반영", 검증은 "rewrite 중 쓰기 부하를 줘도 데이터 유실 없음"이다.

- **명령**: `BGREWRITEAOF`. AOF가 꺼져 있으면 에러, 이미 진행 중이면 중복 시작하지 않고 그 사실을 응답한다(Redis는 "already in progress" 에러).
- **최소 명령으로 재생성**: 키마다 타입별 명령으로 만든다. 4-4에서 정한 TTL 형식을 그대로 쓴다.

  | 타입 | 재생성 명령 |
  |---|---|
  | String | `SET k v` |
  | List | `RPUSH k e1 e2 ...` (한 명령의 인자 수가 너무 크면 나눠서) |
  | Hash | `HSET k f1 v1 ...` |
  | Set | `SADD k m1 ...` |
  | ZSet | `ZADD k s1 m1 ...` |
  | TTL이 있는 키 | 위 명령 뒤에 `PEXPIREAT k <절대 ms>` |

  이미 만료된 키는 쓰지 않는다. 같은 파일을 재생해도 데이터셋이 같아야 하므로, 검증은 "rewrite 전 DB와 rewrite 파일 재생 후 DB 비교"로 한다(4-1의 `TestAOF_RestartRestoresData`와 같은 방식).
- **핵심 쟁점: 락 없는 단일 executor와 백그라운드 직렬화**. `store.DB`는 락이 없고 모든 명령은 executor 하나에서만 실행된다(`internal/network/server.go`). rewrite goroutine이 DB를 직접 읽으면 이 전제가 깨진다. 선택지:
  1. **스냅샷을 복제한 뒤 goroutine이 직렬화** (4-8 BGSAVE와 같은 방식, fork 대체). 복제하는 동안 executor가 멈추고 메모리가 일시적으로 늘지만, 이후 executor는 영향이 없다. 값 객체 중 `Object.Str`/`List`는 "제자리 수정 금지" 불변식이 있어(`internal/store/db.go`, `docs/summary/20261109-in-place-mutation-invariant-summary.md`) 참조만 복사해도 안전한 것으로 보인다. `Hash`/`Set` map과 `ZSet`은 제자리에서 바뀌므로 깊은 복사가 필요하다(⚠️ 코드로 전부 확인하지 않음, 착수 시 점검).
  2. **executor 안에서 키를 조금씩 처리**하고 `Cron`처럼 틱마다 이어서 쓴다. 복제가 필요 없지만, 도중에 바뀐 키를 어떻게 일관되게 담을지가 어렵다.

  제안은 1이다. 4-8과 구현을 공유할 수 있고 정합성 설명이 단순하다.
- **필요한 `store.DB` 확장**: 지금은 모든 키를 순회하는 API가 없다(`Get/Set/Delete/Exists/Len`뿐). 스냅샷(키, 객체 복제, 만료 시각)을 만드는 메서드가 필요하다.
- **rewrite 중 들어온 쓰기**: 실행 중인 AOF에는 그대로 append하면서, 같은 명령(4-4의 `logArgs` 결과)을 메모리 버퍼에도 쌓는다. rewrite가 끝나면 버퍼를 새 파일 뒤에 붙이고 `rename`으로 교체한 뒤 `AOF`가 새 파일을 가리키게 한다. 이 교체는 executor 위에서 해야 `Append`와 경쟁하지 않는다.
- **`appendfsync`와의 상호작용**: 새 파일도 교체 전에 fsync해야 한다. `everysec` goroutine이 교체 중 닫힌 파일을 fsync하지 않도록, `AOF`가 파일을 바꾸는 시점의 동시 접근 경계를 정해야 한다(4-2의 "`Close`는 goroutine 종료를 기다림"과 같은 문제).
- **검증 계획 (계획서 4-5)**:
  - rewrite 전후 DB 동일성(모든 타입, TTL 포함).
  - rewrite 중에 쓰기 부하를 줘도 유실 없음: rewrite를 시작하고 명령을 계속 보낸 뒤 재시작해 마지막 쓰기까지 복원되는지 본다.
  - 파일 크기가 실제로 줄어드는지(같은 키를 반복 `INCR`한 파일로 비교).
- **열린 질문**:
  - 복제 비용: 키가 많을 때 executor가 얼마나 멈추는지, 복제 중 메모리가 얼마나 느는지 측정이 필요하다(⚠️ 미측정).
  - rewrite 중 실패(디스크 가득, 쓰기 오류)하면 옛 파일을 그대로 유지하고 에러를 로그로만 남길지.
  - 거대한 List/Set을 한 명령으로 쓸 때 인자 수 상한(Redis는 64개씩 나눔).
  - rewrite 중 서버를 종료할 때 임시 파일 정리와 `Close` 순서.
  - 자동 트리거(`auto-aof-rewrite-percentage` 같은 설정)는 범위에서 제외할지.

#### 4-2 구현 메모 (`appendfsync`)

- **사용법**: `go run ./cmd/server -aof appendonly.aof -appendfsync always|everysec|no`. 기본값은 Redis와 같은 `everysec`, 잘못된 값은 시작 시 에러로 거부한다.
- **`always`**: `AOF.Append`가 `write` 직후 `fsync`하고, 그 뒤에 응답한다. 실패하면 4-1의 쓰기 실패와 같은 `-ERR failed to write the append only file` 경로를 쓴다. `Logger` 인터페이스는 바뀌지 않았다.
- **`everysec`**: 1초마다 `fsync`하는 goroutine을 둔다. executor는 기다리지 않는다. `fsync`는 `Write`와 동시에 불러도 안전해서 락이 없고, `Close`는 중지 신호를 보낸 뒤 goroutine이 끝나길 기다리고 나서 파일을 닫는다. fsync 실패는 로그만 남기고 클라이언트에는 알리지 않는다.
- **`no`**: 실행 중에는 fsync하지 않는다.
- **`Close`는 정책과 무관하게 마지막에 fsync한다** (⚠️ Redis의 종료 시 동작은 대조하지 않았다).
- **시그니처 변경**: `persist.OpenAOF(path, policy)`.
- **테스트 (`internal/persist/aof_test.go`)**: 정책 파싱, `always`의 Append당 fsync 1회, fsync 에러 전파, `no`는 Close에서만 fsync, `everysec`의 백그라운드 fsync와 Close 후 goroutine 종료. fsync는 주입한 카운터로 호출 횟수만 확인한다(디스크에 실제로 내려갔는지는 검증하지 않는다).

##### 정책별 처리량 벤치마크

`redis-benchmark -p 6390 -t set -q -n 100000`(기본 50 클라이언트, 파이프라인 없음)을 설정마다 서버를 새로 띄워 3회씩 측정했다. 단위는 requests/sec.

| 설정 | 1회 | 2회 | 3회 | 평균 | p50 지연(대표) |
|---|---|---|---|---|---|
| AOF 끔 | 147,929 | 154,799 | 151,515 | 약 151,400 | 0.19 ms |
| `no` | 144,092 | 141,643 | 149,254 | 약 145,000 | 0.21 ms |
| `everysec` | 105,374 | 145,560 | 146,628 | 약 132,500 | 0.21 ms |
| `always` | 337 | 367 | 347 | 약 350 | 약 150 ms |

- **환경**: Apple M5 Pro, Darwin 27.2.0, 로컬 루프백, 서버와 벤치마크 같은 머신. 실행 횟수가 적고 분산을 구하지 않았으니 참고용이다.
- **`everysec` 1회차(105k)는 이상치**로 보인다. 원인은 확인하지 않았다(⚠️ 확인 필요). 2·3회차는 `no`와 같은 수준이다.
- **`always`가 약 430배 느리다**. ⚠️ macOS에서 Go의 `File.Sync`는 `F_FULLFSYNC`(디스크 캐시까지 flush)를 쓰는 것으로 알고 있으며, 이것이 원인일 가능성이 높지만 코드·시스템콜로 확인하지 않았다. Linux의 `fsync` 수치와 직접 비교하면 안 된다.
- 명령이 executor에서 하나씩 직렬 처리되므로 `always`는 fsync 지연이 그대로 처리량 상한이 된다(1/지연 ≈ 요청/초, 50개 클라이언트가 한 executor를 기다림). Redis의 group commit 같은 최적화는 없다.

##### 검증의 한계

- **fsync 효과는 자동 테스트로 입증하지 못했다.** 프로세스 `kill -9`는 이미 `write(2)`로 OS 버퍼에 들어간 데이터를 잃지 않으므로, `always`/`everysec`/`no` 모두 프로세스 종료만으로는 결과가 같다. fsync가 실제로 막아 주는 기계 전체 크래시(전원 차단, 커널 패닉)는 이 저장소에서 재현할 수 없다. 테스트는 fsync 호출 시점·횟수(주입한 카운터)와 goroutine 종료까지만 확인한다.
- 따라서 `everysec`의 "약 1초 이내 손실" 보장은 설계상의 기대이며 실측한 값이 아니다.
- fsync 지연은 `redis-benchmark`가 본 값이고, 서버 끝단(executor)에서는 측정하지 않았다.

#### 4-4 구현 메모 (만료를 절대 시각으로 기록)

- **로그에 남기는 명령을 바꾼다** (`internal/command/propagate.go`의 `logArgs`, `Dispatcher.Handle`이 `Append` 직전에 호출):

  | 실행한 명령 | AOF에 기록 |
  |---|---|
  | `EXPIRE k n` / `PEXPIRE k n` | `PEXPIREAT k <절대 ms>`, 이미 지난 시각이라 키가 지워졌다면 `DEL k` |
  | `SET k v EX\|PX n [NX\|XX]` | `SET k v PXAT <절대 ms>` (NX/XX는 뺀다), 키가 이미 사라졌다면 `DEL k` |
  | `EXPIREAT`, `PEXPIREAT`, `SET ... PXAT`, 그 외 | 받은 그대로 |

  절대 시각은 명령이 실제로 저장한 값(`db.ExpireAt`)을 읽어 쓴다. 값과 TTL을 한 명령으로 기록하므로, `SET` 다음 `PEXPIREAT`를 따로 쓸 때처럼 그 사이에서 죽어 TTL 없는 키가 남는 일이 없다.
- **`SET ... PXAT <ms>` 추가** (`dispatcher.go`의 `set`): 위 기록을 재생하기 위한 옵션이다. 0 이하는 `invalid expire time`, `EX`/`PX`와 같이 쓰면 syntax error, 이미 지난 시각이면 `OK`를 응답하고 키를 지운다. ⚠️ `EXAT`는 추가하지 않았다(필요 없음).
- **NX/XX를 빼도 되는 이유**: 명령이 이미 성공한 뒤에 기록하고, 로그를 순서대로 재생하면 같은 상태에서 같은 판단이 나온다.
- **재시작 시 동작**: 재생 시각이 원래 만료 시각을 지났다면 `PEXPIREAT`/`PXAT`가 곧바로 키를 지운다. 꺼져 있는 동안 만료된 키가 되살아나지 않는다. lazy/active expiry로 지워진 키의 `DEL`은 여전히 기록하지 않지만, 재생 때 같은 시각 비교로 지워지므로 결과가 같다(⚠️ 시스템 시계를 되돌리면 이 가정이 깨진다).
- **검증**: `internal/command/ttl_aof_test.go`
  - 상대 TTL 명령이 어떻게 기록되는지 10개 케이스.
  - `SET ... PXAT` 동작(정상, 대소문자, 0·음수·숫자 아님, 값 누락, EX/PX와 혼용, 과거 시각, 거부 시 기존 값 유지).
  - 재시작 후 TTL: 50초 뒤 재시작하면 100초 TTL은 50초가 남고, 30초 TTL 키는 되살아나지 않고, TTL 없는 키는 그대로.
  - 실제 프로세스로도 `SET a v EX 100`·`EXPIRE s 3` 후 5초 뒤 재시작해, `a`의 PTTL이 약 5초 줄어 있고 `s`는 사라진 것을 확인했다.

#### 4-3 구현 메모 (말단 손상 복구)

- **동작**: 파일이 명령 중간에서 끝나면(`protocol.ErrIncomplete`) 그 불완전한 명령은 적용하지 않고, 파일을 마지막 완전한 명령의 끝까지 `os.Truncate`한 뒤 시작을 계속한다. 로그에 `aof: <path> ended in a partial command; truncated N bytes`를 남긴다. Redis `aof-load-truncated yes`와 같은 방식이다.
- **왜 잘라내나**: 그대로 두면 이후 append가 잘린 바이트 뒤에 붙어 파일 전체가 다시 파싱 불가가 된다.
- **시그니처**: `persist.Load(path, apply) (n int, truncated int64, err error)`. `truncated`는 잘라낸 바이트 수다. `Load`가 파일을 수정하므로 이름보다 부작용이 크다는 점에 주의(⚠️ 호출 지점이 `main.go` 하나뿐이라 분리하지 않았다).
- **복구하지 않는 경우**: 말단이 아닌 손상(알 수 없는 바이트, 배열이 아닌 값, 빈 배열, null/정수 원소)은 이전처럼 손상 앞까지 적용하고 에러로 중단하며 파일은 건드리지 않는다. Redis의 말단 복구와 같은 범위다.
- **알려진 한계**:
  - ⚠️ 파일 전체가 메모리에 있어 `ErrIncomplete`는 항상 "파일 끝"을 뜻한다. 그런데 중간의 깨진 길이 헤더가 큰 값(예: `$99999999`)이면 파서가 "더 읽어야 함"으로 보고 그 지점부터 끝까지를 말단으로 잘라낼 수 있다(⚠️ 파서의 길이 상한과 함께 확인 필요, 미검증).
  - 잘라낸 바이트는 복구 불가로 삭제된다(백업 없음).
- **검증**: `internal/persist/aof_test.go`의 `TestLoad_TruncatedTailIsDroppedAtEveryCut`이 명령 3개(바이너리 값 포함) 파일을 **모든 바이트 위치(0~끝)**에서 잘라, 완전한 명령까지만 적용되고 잘린 바이트 수와 파일 내용이 맞는지 확인한다. `TestLoad_AppendAfterTruncatedTailStaysReplayable`는 복구 후 append한 파일이 다시 정상 재생되는지 본다. 실제 프로세스로도 잘린 AOF로 시작해 복구 로그, 앞 명령 복원, 이후 쓰기를 확인했다.

#### 4-1 구현 메모

- **사용법**: `go run ./cmd/server -aof appendonly.aof`. 기본값은 빈 문자열이라 영속성이 꺼져 있다(Redis `appendonly no`). 시작 시 파일이 있으면 재생하고(`aof: replayed N commands`), 이후 쓰기 명령을 이어서 append한다.
- **파일 형식 (`internal/persist/aof.go`)**: 클라이언트가 보낸 것과 같은 RESP 배열을 그대로 붙인다. `persist.Load(path, apply)`가 `protocol.Parse`로 순서대로 읽어 콜백에 넘긴다. `persist`는 `command`를 import하지 않고(레이어 방향 유지) 콜백으로 재생한다.
- **무엇을 기록하나**: 명령 테이블의 `write` 플래그가 있고, 에러가 아니며, **실제로 데이터가 바뀐 명령만**. `store.DB`의 변경 카운터 `dirty`를 명령 전후로 비교한다(`Dispatcher.Handle`). `Set/Replace/Delete(있던 키)/SetExpire/Persist(TTL 있던 키)`가 올리고, 맵을 직접 수정하는 `HSET/HDEL/SADD/SREM/ZADD/ZREM`은 `db.MarkDirty()`를 호출한다. 그래서 `SET NX` 실패, 없는 키 `DEL`, 이미 있는 원소 `SADD`, 같은 점수 `ZADD`, `LPOP k 0`은 파일에 남지 않는다. `HSET`은 Redis처럼 같은 값을 다시 써도 변경으로 센다. lazy/active expiry는 변경으로 세지 않는다.
- **기록 시점**: 명령 실행 직후 응답 전에 `write(2)` 한 번(`O_APPEND`). 쓰기에 실패하면 `-ERR failed to write the append only file`을 응답한다(⚠️ 이때 메모리에는 이미 반영돼 있다. Redis는 정책에 따라 종료하거나 재시도하며 이 부분은 다르다).
- **재생 중에는 로그를 붙이지 않는다**: `main.go`의 `openAOF`가 재생을 끝낸 뒤에 `SetLogger`를 호출한다. 재시작을 반복해도 파일이 커지지 않는다.
- **알려진 한계 (이후 작업에서 해소)**:
  - **TTL (4-4에서 해소)**: 4-1 시점에는 `EXPIRE`/`PEXPIRE`/`SET ... EX|PX`가 상대 시각 원문 그대로 기록돼 재시작 후 TTL이 다시 시작했다. 아래 4-4 메모 참고.
  - **fsync 없음 (4-2에서 정책 추가)**: 4-1 시점에는 fsync가 없어 기계 전체가 죽으면 최근 명령을 잃을 수 있었다. 이제 `-appendfsync`로 선택한다.
  - **손상 파일 (4-3에서 말단은 해소)**: 잘린 말단은 복구하지만 중간 손상은 여전히 손상 앞까지 적용하고 시작을 중단한다(`log.Fatalf`). 아래 4-3 메모 참고.
  - **재생은 파일 전체를 메모리에 읽는다**, 파일은 계속 커진다(rewrite는 4-5).
- **검증**: 단위 테스트(`internal/command/aof_test.go`: 기록 기준 53개 케이스, 모든 타입의 쓰기 → 파일 → 다른 DB에 재생해 읽기 결과 비교; `internal/persist/aof_test.go`; `store`의 dirty). 실제 프로세스로도 `kill -9` 후 재시작해 String/List/Hash/Set/ZSet 복원과 재시작 후 쓰기 이어붙임을 확인했다.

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
