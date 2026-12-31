# 安全审查指引

2026-11-06。本文给人工安全审查用：按信任边界列出每处要成立什么、由哪段代码保证、哪些测试证明、审查时该看什么，以及已知没有覆盖的地方。它不是审查结论。上线准入（docs/DEPLOYMENT.md 上线清单第 19 项）之前，建议由人按本文逐项看过，结论另写一份记录。

文中的函数名与测试名比行号稳定；行号指 2026-11-06 的 main。

## 先读

- docs/s00/ARCHITECTURE.md：来源产品负责事实与授权，平台只存自己的资产。
- ADR 0003（出具由来源产品确认）、ADR 0006（嵌入）、ADR 0007（对象存储）、ADR 0008（控制台的安全姿态）、CODING_STANDARDS.md。
- 平台的四条立场，下面各节都是它们的落实：
  1. 结果在读取时授权：查看、翻页与下载时服务端都再问来源产品当前授权；撤权、过期、授权不可用或完整性失败都拒绝披露。
  2. 存储里的每次披露都限定到所有者；PostgreSQL 再用行级安全兜底。
  3. 调用方不能在请求里提供身份、权限或预算。
  4. 日志、拒绝信息与指标只带计数和代码，不带凭据、令牌或数据值。

## 1. 访问令牌

要成立的：只有配置的发行方签发、发给本平台、带所需 scope、仍在有效期内的访问令牌能换成身份；身份来自配置里的绑定表，不来自令牌里的任意字段。

- 代码：`identity/accessjwt/verifier.go`。认证在 `Authenticate`（122 行起），JWKS 解析在 `publicKeys`，原子替换在 `Replace`。
- 规则（审查时逐条对照代码）：
  - 凭据只取 `Authorization: Bearer`，长度有上限；三段式，头部恰好 `alg`、`typ`、`kid` 三项；`alg` 只认 RS256，`typ` 只认 `at+jwt`；`kid` 必须是已配置的密钥。
  - 配置写明 `token_profile: hydra` 时（ADR 0040）`typ` 只认 `JWT`，scope 可以是列表 `scp`。这时类型分不出 ID 令牌，靠的是：受众是本平台而不是客户端（配置拒绝两者相同）、必须有 `client_id` 与 scope、带 `nonce`、`at_hash`、`c_hash` 的一律拒绝，以及只给平台访问令牌的那把公钥。代码：`accessType`、`idToken`、`scopeList`；测试：`profile_test.go`、`server/hydra_test.go`。
  - 先验签名（RSA PKCS#1 v1.5、SHA-256），再解析载荷。
  - 载荷带 `act` 或 `cnf` 即拒绝；`iss` 精确相等，`aud` 含本平台，`jti` 必须有。
  - `iat ≤ 现在 < exp`，`exp - iat ≤ max_token_lifetime`，`nbf` 若有须已到。没有时钟偏差容忍：发行方的时钟快一秒，令牌就被拒绝。
  - 身份 = 绑定表里 (`sub`, `client_id`) 对应的那一项；scope 不够时回答 `insufficient_scope`，不当作未认证。
  - JWKS 只认 RSA，模长 2048–4096 位，指数只认 65537，最多 16 把，未知字段拒绝。
  - 重载（SIGHUP）原子替换整套配置，失败时旧配置继续生效，进行中的认证按旧配置完成。
  - 绑定里的每个产品必须有该租户的连接（ADR 0016）：启动与 `check-config` 拒绝，重载以 `ISSUER_BINDING_UNSERVED` 拒绝；`GET /session` 只列出有连接的产品。启动行与重载行记录绑定文件与连接的 SHA-256 和增删改数目，不记任何标识（`server/connections_test.go`）。
- 测试：`identity/accessjwt` 的 24 个测试，尤其 `TestRejectJOSEAndCompactTokenAttacks`、`TestRejectInvalidAccessTokenClaims`、`TestAnUntrustedKidIsRefusedWithoutNamingAKey`、`TestTokenWithoutReportingScopeIsDenied`、`TestOnlyAuthorizationHeaderProvidesCredentials`、`TestFailedReplaceLeavesThePreviousConfigurationInForce`、`TestAStolenTokenIsBoundedByItsLifetimeAndNotRevocable`；`server` 的 `TestReloadAppliesRotatedKeysAndBindingsAndKeepsTheOldOnesOnFailure`、`TestSessionOverTLSWithRealTokens`；`transport/httpapi` 的 `TestHTTPAuthenticationFailureChallengesWithoutLeakingCredentials`。
- 审查时看：这是只用标准库手写的 JWT 校验，没有用现成的库，值得逐行看——每个解析都有上限、比较都是精确的、每条失败路径都走 `denied()`。
- 已知不覆盖：没有吊销，被盗的令牌只受寿命限制；JWKS 不自动发现，靠文件与重载；真实发行方未接入（docs/ACCESS_JWT.md，上线清单第 11、16 项）。
- 浏览器登录（S15-A，ADR 0019）：要成立的是“登录只是拿到令牌的另一种方式，不新增信任”。代码：`identity/signin/signin.go`（`Check`、`Exchange`）、`transport/httpapi/signin.go`（`WithSignIn`）、`console/assets/app.js` 的 `takeSignInReturn`、`setupSignIn`、`beginSignIn`。要点：两个路由不认证；授权码只在服务端向配置的令牌端点兑换（HTTPS、可配 CA、不跟随重定向、超时 10 秒、回答 ≤ 64 KiB、同时 ≤ 16 个）；换到的访问令牌先经 `Authenticate` 判过才交给页面，之后每个请求照旧验证；ID 令牌只比较 nonce，不用于授权，与刷新令牌一起丢弃；同一 code 在本进程内十分钟内只兑换一次；回调地址是唯一配置值（`…/console/`），服务端从不重定向；拒绝只回固定代码，日志只记结果词。浏览器端：PKCE 校验串、state 与 nonce 只在一次跳转期间存在本标签页 sessionStorage 的一项里，页面加载时先读出并删除，code 立即从地址去掉；state 不符、无记录或超时则不发请求。机密客户端的密钥只来自环境变量 `REPORTING_SIGN_IN_CLIENT_SECRET`，配置文件拒绝像密钥的字段名。测试：`identity/signin` 的 `TestAGoodCodeIsExchangedOnce`、`TestRefusalsOfTheProvider`、`TestAnswersThatAreNotATokenAnswer`、`TestTimeoutsAndUnreachableProviders`、`TestAConcurrentReplayAndTheBoundOnExchanges`、`TestConfigurationRules`；`transport/httpapi` 的 `TestSignInExchangeAnswersFixedCodes`、`TestSignInExchangeEndToEndWithAFakeProvider`；`server` 的 `TestServerSignInWithAFakeProvider`、`TestConfigSignInSection`；DOM 测试中以 `S15-A:` 开头的五个。审查时看：`Exchange` 的每条失败路径是否只回固定错误、`nonceMatches` 只做比较；控制台在发出兑换请求前的 state 检查；`WithSignIn` 判令牌时用的是部署自己的 `Authenticate`。

## 2. 演示服务

要成立的：演示只在本机用，不能变成生产入口。

- 代码：`cmd/reporting-demo/main.go` 只接受回环监听地址（230 行）；`transport/httpapi/api.go` 开头的演示认证要求恰好一个 `Authorization` 头，用 `hmac.Equal` 常数时间比较；PostgreSQL 夹具只接受固定库名与回环主机。生产服务端拒绝自称模拟器的适配器，除非配置写明 `allow_simulator`（docs/DEPLOYMENT.md，`server/start_test.go`）。
- 测试：`TestFixtureRefusesOtherDatabaseAndRemoteHost`、`TestTheDemosLogCarriesNoTokenAndNoKey`、`TestDemoCursorKeysAreDerivedFromTheTokensAndNeverNamedInARefusal`、`TestStartRefusalsNameTheStepAndCarryNoSecret`。
- 已知不覆盖：演示令牌是一个共享密钥，不是 OIDC。

## 3. 授权与隔离

要成立的：一个身份只能看到、改动自己的任务、快照、产物、模板、看板、布局与图片，而且只能看到来源产品此刻仍授权给它的数据。

- 来源授权：查询、翻页（`Rows`）、下载（`Download`）、提交导出与出具、查看任务都经 `reporting/service.go` 的 `current` 或 `currentScope`（读取过期之后仍保留的结果，见“保留到读取之后的结果”）调用适配器的 `AuthorizeCurrent`，再问来源产品；worker 执行任务前也再问一次；文档预览与检查在渲染之后、回答之前再确认一次。测试：`TestDocumentPreviewPrivateFrozenAndReauthorizedAfterRender`、`TestDocumentChecksAuthorizeAgainBeforeAnswering`、`TestBandedTemplatesAreAuthorizedAgainstTheDataset`、`TestEveryReferenceOfACodedTemplateIsAuthorized`。
- 所有者限定：测试 `TestImagesAreUploadedListedAndServedToTheirOwnerOnly`、`TestTemplateMetadataCurrentTargetRightsAndOwner`、`TestDashboardRoutesPrivateCurrentCatalogAndSeparateFromLayouts`、`TestQueriesInFlightBoundOneIdentityAndLeaveAnotherAlone`。
- 调用方不能提供权限：严格 JSON 拒绝权限字段、`null`、重复键与多余的根。测试：`TestStrictJSONRejectsAuthorityNullDuplicatesAndExtraRoots`、`TestHTTPRejectsUntrustedAuthorityAndAmbiguousJSON`。
- 行级安全（迁移 007）：每个事务设置身份上下文，没有上下文就没有行；清理只在 worker 范围里跨身份删除。启动与就绪检查（`storage/postgres/production.go` 的 `rlsProblems`、`RoleProblems`）拒绝被关掉的行级安全、被删改或新增的策略，以及带 `BYPASSRLS` 的平台角色。测试：`integration/rls_test.go`，由 `TestPostgresMigrations` 的 `row_level_security` 子测试运行；其中 `the_mistake_on_purpose_leaks_nothing_under_a_context`（故意漏写所有者条件也不泄露）最关键。
- 角色：迁移角色、应用角色（SELECT、INSERT、UPDATE，不能删除）、可选的清理角色；授权语句在 `Grants` 与 `GrantSweeper`。
- 审查时看：新增的仓库方法是否都带所有者条件；新增的表是否有策略，并且被 `rlsProblems` 检查到。
- 已知不覆盖：数据库超级用户与表的所有者天然绕过行级安全（docs/OPERATIONS.md “Row-level security”）。

## 4. HTTP 边界

- 请求体：读取前用 `http.MaxBytesReader` 限制。测试：`TestEveryRouteThatReadsABodyRefusesAnOversizedOneBeforeParsingIt`。
- 并发与配额：超过 `max_in_flight` 回答 503 `OVERLOADED`（`transport/httpapi/inflight.go`）；每身份的配额在数据库时钟与身份锁下计数。测试：`TestMaxInFlight*`、`TestQuota*`、`TestAdmissionCountsByTheDatabasesClockUnderTheIdentitysLock`。
- 响应头：每个 API 回答都带 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY` 与 `frame-ancestors 'none'`（`transport/httpapi/api.go` 的 `secured`）；上传的图片以 `default-src 'none'; sandbox` 提供（`transport/httpapi/document_assets.go`）。测试：`TestEveryRouteAnswersWithTheSecurityHeaders`。
- 拒绝信息只带代码与位置，不回显值。测试举例：`TestIssueByGroupRefusalsAreThePreviewsAndCarryNoValue`、`TestIssuerRefusesAGroupWhoseFieldDiffersWithoutNamingTheValue`。
- 分页游标：由密钥环 HMAC-SHA256 签名；验证时环里每把密钥都算一遍、不提前退出，耗时不透露是哪把签的（`reporting/service.go`）。快照过期后游标失效。测试：`TestCursorRing*`、`TestPaginationContinuesAcrossARestartThatRotatesTheCursorKey`、`TestACursorStopsWorkingWhenItsSnapshotExpires`。

## 5. 控制台与嵌入页

要成立的：页面上的任何数据（列名、单元格、模板名）都只作为文本显示；令牌只在内存；只有配置的产品来源能把嵌入页放进框架、与它交换消息。

- 响应头：`console/handler.go` 的 `policy` 是 `default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; object-src 'none'`，`frame-ancestors` 平时是 `'none'`，只有嵌入页对配置的来源放开；另有 `X-Frame-Options: DENY`、`nosniff` 与 `Referrer-Policy: no-referrer`。测试：`console` 包的 7 个测试。
- 不写标记：控制台只用 DOM API 建节点（ADR 0008）；ESLint 拒绝 `innerHTML`、`outerHTML`、`insertAdjacentHTML`、`eval` 与 `new Function`（`eslint.config.mjs`，CI 执行）；DOM 测试用 `<img src=x onerror=…>` 这样的名称检查它们只显示为文本。
- 令牌：只在内存，不进 URL、浏览器存储、日志或任务；退出或 401 清空页面数据（docs/CONSOLE.md）。浏览器登录（S15-A）只在跳转到身份提供方的那一次导航期间把 PKCE 校验串、state 与 nonce 存在 sessionStorage 的一项里，页面加载时先删除；登录后存储为空（DOM 测试断言）。下载的文件先在浏览器里用 Web Crypto 核对 SHA-256，再交给用户（`console/assets/app.js`）。
- 嵌入：允许的来源是精确的序列化来源，http 只允许回环地址且要显式打开（`embedding/embedding.go`；`TestAcceptsOnlyExactSerializedOrigins`、`TestLoopbackHTTPOnlyWhenAskedAndOnlyForLoopbackAddresses`、`TestNilAndEmptyAllowNothing`）。嵌入页只处理来自父窗口、来源正确的消息（`console/assets/embed.js` 的 `onMessage`，65 行）；发给父窗口的消息是封闭列表、带精确的目标来源、不带值；不在框架里或地址不对时不通信（`console/embed.dom.test.mjs`）。
- 审查时看：`console/assets/app.js` 里每一处把服务端回答写进页面的地方；`console/assets/embed.js` 的消息处理。

## 6. 渲染与导出

要成立的：模板与数据都来自用户，渲染它们不能执行代码、读不该读的文件或访问网络。

- Typst 进程（`export/pdf/run_linux.go`）：新的用户、网络与 IPC 命名空间（没有网络）；父进程退出即 SIGKILL；内存、文件大小与 core 有上限；`--root` 是每个任务自己的临时目录；字体只用指定目录（`--ignore-system-fonts`、`--ignore-embedded-fonts`）。可执行文件在 `export/pdf/writer.go` 的 `New` 里按 SHA-256 核对，执行的是已打开的那个文件（`/proc/self/fd/3`），之后被改动或替换即拒绝；他人可替换的目录也拒绝。测试：`TestNewChecksTheBinaryAndTheLimits`、`TestUnchangedDetectsModifiedOrReplacedFiles`、`TestDirectoriesOthersCouldReplaceAreRefused`、`TestNewChecksTheHostBeforeAnythingElse`、`TestTypstFailsClosed`、`TestTypstWithAHardCoreLimitOfZero`、`TestAcquireLimitsConcurrentRenders`。
- 没有模板注入：Typst 源码是平台内置的固定文件（`export/pdf/template.typ`、`export/pdf/document.typ`），用户的模板与数据只写进 `data.json`，由 `json("data.json")` 读取；图片在临时目录里的文件名由平台按摘要生成（`image-<摘要前 8 字节>.<扩展名>`，`export/pdf/coded.go`），不来自调用方。审查时看：`.typ` 文件里没有 `eval`，`data.json` 的值只作为文本、数字与平台生成的文件名使用。
- 图片（PNG 或 JPEG）与底图（PNG）：都先按大小拒绝（各 512 KiB），再只读图片头取尺寸；图片每边最多 2000 像素，渲染前按模板记下的 SHA-256 核对（`doctemplates/images.go` 的 `ImageInfo`，`doctemplates/assets.go`；`TestAnImageIsContainedAndCheckedAgainstItsDigest`）。
- XLSX：每个值都写成文本单元格（`export/xlsx` 用 `SetCellStr`），不生成公式；没有 CSV 导出。
- CI 用 `scripts/check_pdf_export.py`（含反例）与 veraPDF 检查生成的 PDF。

## 7. 正式出具

要成立的：编号与确认只来自来源产品；一个任务最多对应一个确认的编号；任何结果都能与来源产品对账（ADR 0003）。

- 代码：`issuance/issuer.go` 只渲染已发布的冻结版本；worker 以租约与代际围栏发布结果，旧代际的写入失败。
- 测试：`integration/fencing_test.go` 的 `TestLeaseGenerationAndAtomicPublication`；`reporting/issue_test.go`（`TestIssueFailureDoesNotVoidWhatAnotherOutcomeOwns`、`TestIssueAdapterAnsweringWithTheLeaseErrorIsAnIntegrityFailure`）；`TestIssueRefusedByTheLayoutLeavesNothingReservedAtTheProduct`、`TestIssuerRendersOnlyThePublishedFrozenVersion`；PostgreSQL 上的 `TestDurablePostgresIssues`。
- 已知不覆盖：还没有任何真实产品的出具合同与对账（上线清单第 17、18 项）。

**作废已出具的单据（S24-A，ADR 0025 决定 1–6，docs/S24A_SCOPE.md）。** 这是一条由人触发、到达来源产品的写路径，理由是其中唯一的自由文本。

- 要成立的：由来源产品决定——平台只有拿到产品的回执才记录作废，从不自己把单据标成已作废；编号不再使用；出具记录的每个字段都不变，作废是它旁边一条只增不改的行；应用角色对这张表只能插入与读取，不能改、不能删；行级安全把它限定在出具记录的所有者；作废的审计事件写不进，整个请求失败、什么都不留；`VoidIssue` 与 worker 的失败路径不变；没有该能力的适配器或连接，行为与此前完全相同；错误、日志与指标不带理由、编号或任何数据值；一切有界。
- 次序与对账：`POST /issues/{id}/cancellation` 需要 `issuer` 角色，只对本人已成功的出具（他人的一律 404）；执行前写审计 `issue.cancel` 的 `requested`（写不进则 503，产品未被询问）；先问产品、后记录，所以“平台说已作废而产品没有作废”不会出现；反过来（产品已作废而平台没记下：回执丢失，或记录与其审计事件写不进）由同一个人再次请求补齐——产品按任务 ID 幂等，回答同一张回执。产品的回执按合同核验（属于该任务、引用为 1–128 个可打印 ASCII、整秒、不早于确认时间），不合格即 `INTEGRITY_FAILURE` 且不记录；产品说“没预留过”这个平台持有其确认的任务，或用平台自己的拒绝码回答，同样按不可信处理。
- 理由：1–200 个字符（按字符计，不按字节）、单行、无控制字符（`ValidCancellationReason`，与其他人写文本同一条规则）；请求体只能是 `{"reason": "…"}`（严格 JSON，4 KiB）；原样交给产品（协议里按数据传递）并存入作废行，只回显给出具记录的所有者；不进入任何错误文本、日志行、指标标签或审计事件。
- 已作废的文件不再提供下载：`GET /artifacts/{id}/content` 回 409 `ISSUE_CANCELLED`，由该文件自己的出具记录判定；记录继续给出编号、摘要与页数，供核对已流出的副本。平台不改文件、不追回副本。
- 存储：迁移 014 的 `issue_cancellations`，主键即出具 ID（一张单据至多一条）；策略 `identity`（SELECT，本身份）与 `issue_owner`（INSERT，本身份且该出具记录对它可见）；没有 UPDATE/DELETE 策略，也没有 worker 策略；清理（sweep）不碰它。角色检查拒绝对它持有 UPDATE、DELETE 的应用角色。
- 能力：`GET /capabilities` 的 `issue_cancellation` 按产品给出布尔值，只说明连接是否声明了能力，不泄露产品的任何规则；`http` 适配器靠连接选项 `cancellation` 声明，且要求连接可出具。
- 代码：`reporting/issue_cancellation.go`（`CancelIssue`、`fromCanceller`、`ValidCancellationReason`）、`reporting/service.go`（`artifact`、`issueRecord`）、`reporting/repository_contract.go`（`ValidateCancellation`）、`storage/memory/repository.go`、`storage/postgres/cancellations.go`、`storage/postgres/production.go`（`appendTables`、`cancellationPolicies`）、迁移 `014_issue_cancellations`、`transport/httpapi/api.go`（路由、`RequiredRole`、`AuditAction`、`classify`）、`adapters/httpsource/httpsource.go`（`cancelDocument`）、`adapters/httpsource/sourcetest`、`adapters/httpsource/conformance/cancellation.go`（X1–X4）、两个合同模拟器的 `CancelDocument`。
- 测试：`reporting/issue_cancellation_test.go`（`TestCancelIssueAsksTheProductThenRecordsTheReceipt`、`TestCancelIssueRefusesBeforeTheProductIsAsked`、`TestCancelIssueRefusedByTheProductWritesNothing`、`TestCancelIssueHoldsTheReceiptToTheContract`、`TestCancelIssueIsCompletedByARetryAfterThePlatformFailed`、`TestCancelIssueFailsClosedWhenItsAuditEventCannotBeWritten`、`TestConcurrentCancellationsOfOneIssueRecordOnce`、`TestDownloadRefusesACancelledIssuesFileByItsOwnRecord`、`TestCancellationReasonRequestAndReceiptForms`）；两个存储同一份合同 `an_issue_cancellation_is_kept_once_beside_its_record_with_its_audit_event`（`TestMemoryContract`、`TestPostgresContract`）；PostgreSQL 上 `TestPostgresMigrations` 的 `issue_cancellations_step_…` 与 `row_level_security` 下的 `a_cancellation_is_its_issues_owners_and_is_never_rewritten`；`TestDurableDocumentAuthority`（持久模拟器的作废场景与并发）；`transport/httpapi/issue_cancellation_test.go`（四个测试：路由、拒绝、能力、审计失败与重试补齐）；`adapters/httpsource/cancellation_test.go`（回执被篡改的 22 种情形等）；`cmd/reporting-source-check` 的 `TestASourceThatCancelsWronglyFailsTheCancellationRules`；`server` 的 `TestTheShippedServerCancelsAnIssueThroughAnHTTPSource`（日志不含理由、编号、引用、凭据或来源地址）。
- 审查时看：新加的错误文本与日志行是否仍然只带代码；`fromCanceller` 之外是否有路径把适配器的错误原样交给调用方；`issue_owner` 策略的 EXISTS 子查询依赖 `assets` 上 007 的策略——改动后者时要重看前者。
- 已知不覆盖：没有任何真实产品实现作废路由；平台不自动重试（作废是人的行为，由人再次请求补齐）；同租户的同事不能作废他人的单据（记录属于其所有者，登记簿是否对租户开放另行决定）；理由作为业务文本存库并进入备份；产品侧是否在所有情况下拒绝无权主体，是产品的义务，检查器的 X3 只证明一个未知主体被拒。

**成批出具（S24-B，ADR 0025 决定 7–10，docs/S24B_SCOPE.md）。** 一批就是许多次普通的出具，没有新的权限，也没有替人运行的东西。

- `POST /issue-plans` 需要 `issuer` 角色，只读：不入队、不保存、不写审计，也不向来源要号；检查与 `POST /issues` 逐项相同，来源产品被询问的次数不多于一次入队。至多 500 份，超过时只回答份数。被拒的一份以它在请求里的位置指出，不带值；计划里的分组键是调用者自己快照里的数据。
- `batch` 是客户端生成的 32 位十六进制标签，只能用于出具；它与请求的其余部分一起由幂等键绑定，不发给来源产品，不赋予任何权限。别人用同一个标签，彼此看不见也不互相计数（007 的行级策略；另有不带身份条件的查询测试）。
- 每人每个标签至多 500 份，与入队在同一步里计数，并发请求也越不过；第 501 份是 413。每一份仍各自受配额约束、各自写审计。
- 测试：`transport/httpapi/issue_plans_test.go`、`transport/httpapi/issue_batch_test.go`、`integration/batch_test.go`（`TestMemoryBatchBound`、`TestDurablePostgresContract` 的 `batches`、`TestPostgresMigrations`）。

**汇总（S30，ADR 0036，docs/S30A_SCOPE.md）。** 平台把已经冻结的行分组相加。报表可以把这些数字当作自己的，每次都与来源的合计核对，这是负责人 2026-12-25 的决定。

- 汇总不多给任何数据：它只用调用者自己快照里的行（他人的一律 404），检查与读一页行相同；大结果读完以后、回答之前再问一次来源。换分组不能看到明细里没有的东西。
- 只加目录里声明 `sum` 的指标，精确十进制，不经浮点数；所有分组之和必须等于来源给的合计，不等就是 409 `INTEGRITY_FAILURE`，一个数字也不给。来源把不能相加的指标错标成可相加，会在这里暴露。
- 上限在分组时就生效：一次请求 12 份、100,000 组、横向 60 组、5,000 行答案；一个进程同时两个大结果，每人受 `queries_in_flight` 限制。拒绝信息只有位置、代码与上限，没有数据。
- 导出文件里读者改过的汇总由服务端重新核对形状与数据集，不采信页面算出的任何数字。
- 什么都不保存，没有新的表。不写审计，与读一页行相同；导出照旧写。
- 测试：`reporting/summary_test.go`（独立用有理数核对、权限中途撤回、每个上限）、`transport/httpapi/summaries_test.go`、`export/xlsx/summary_test.go`、`export/pdf/typst_summary_test.go`。

**不带编号的打印（S32-A，ADR 0034，docs/S32A_SCOPE.md）。** 拣货单、箱标这类没有编号的单据，从报表的一次运行成批打成一个 PDF。它是一次导出，不是出具：不向来源要号，出具登记簿里没有它。能打开报表的人就能打印作者允许的单据，不另设权限；每页都印“PRINTED 时间 - 编号”，不能关掉。两条都是负责人 2026-12-25 的决定。

- 能打印什么由报表决定（`presentations[].print`），没有“直接打印某个模板”的路由。共享空间的报表要由第二个人发布才生效。带出具编号的模板标不成可打印，保存、计划、打印、渲染四处都拒绝。
- 运行的报表版本必须是现在已发布的那一版（自己的空间也一样）：草稿不能打，报表换版或撤回之后，旧的运行也不能再打（409 `SUPERSEDED`）。已经入队的任务照做，与导出相同。
- 数据只来自调用者自己的快照（他人的一律 404）。计划前后各问一次来源；任务渲染前再问一次，每次下载也再问。背景与图片在渲染时按所有者重新取。
- 每页的空带印 `PRINTED <当地时间与偏移> - <任务 id>`，模板去不掉。审计事件 `report.print` 的对象就是这个 id，凭一张纸能查到是谁打的。
- 上限：一次 500 份、1000 页、12 MiB 版面；计划至多 2,000 份、同时两个；行至多 20,000 行且 16 MiB。超过的在渲染前就被拒绝。拒绝信息只有代码、带名、元素名和序号；计划里的分组键是调用者自己快照里的数据。
- 迁移 023 只放宽审计动作的检查约束；有打印的审计事件或任务时拒绝回退。
- 测试：`reporting/print_test.go`（`TestAPrintIsAuthorizedNow`、`TestAPrintJobIsWhole` 等）、`transport/httpapi/prints_test.go`、`export/pdf/typst_print_test.go`、`issuance/print_test.go`、`integration/prints_test.go`。
- 已知不覆盖：打出的纸离开平台后不受控制；同一次运行可以重复打印，每次是另一个任务 id 和另一条审计。

## 8. 存储、密钥与日志

- 数据库连接：生产存储要求 `sslmode=verify-full`；连接串解析失败时不回显它（可能含密码）。代码：`storage/postgres/production.go`；测试：`TestOpenProductionRefusalsCarryNoPassword`。
- 对象存储（`storage/objects/`）：只接受 https，可以指定只信任某个 CA；http 只允许回环地址且需显式参数；密钥只从环境变量读，给密钥的参数被拒绝；不跟随重定向，每个请求有超时；取回的对象先按库里记录的长度与摘要核对，再返回。签名（SigV4）是手写的，用规范公开的示例测试。测试：`TestSigV4MatchesTheSpecificationsPublishedExamples`、`TestHTTPSIsVerifiedAgainstTheNamedCAAlone`、`TestRedirectsAreNotFollowed`、`TestGetChecksTheObjectAgainstTheRowBeforeReturningAByte`、`TestErrorsCarryNoBodyKeyEndpointOrCredential`、`TestTheKeysAreTheEnvironmentsAndAFlagForEitherIsRefusedWithoutRepeatingIt`。
- 密钥文件：必须是私有的普通文件，不能是符号链接；公开的文件不能被他人写（`server/files.go`）；私有目录要求 0700。测试：`TestSecretFilesMustBePrivateRegularAndNotSymlinks`、`TestPublicFilesMustNotBeWritableByOthers`。
- 日志、拒绝信息与指标只带计数与代码。测试：`TestConfigRefusalsCarryNoSecret`、`TestCheckConfigPrintsCountsAndNoValue`、`TestWorkerFailuresAreLoggedByCodeOnly`、`TestAPanicInAHandlerIsLoggedWithoutItsValue`。`/metrics` 默认关闭，只能监听回环地址、不能与 API 同端口，标签只有服务端选定的值（`server/metrics.go`，`TestMetricsListener`）。
- 追踪（S14-A，`tracecontext/`）：只读一个 `traceparent` 头，按规范严格解析（小写十六进制、长度、全零 ID、版本 `ff`），只保留两个 ID 与 sampled 位；无效或多个值就开始新的追踪。`tracestate` 不读、不记、不回、不转发（调用方可放任意内容，来源产品在信任边界之后）。调用方能选 `trace_id`，所以它只用于关联，不证明什么；`request_id` 始终由服务端生成。测试：`tracecontext` 包的解析测试、`TestTheServerSpanContinuesAValidTraceparentAndReachesTheAdapter`、`TestAJobRunsInATraceOfItsOwnAndItsFailureNamesIt`。
- 审查时看：SigV4 与 JWT 校验一样是手写的；新加的日志行是否只带代码。

## 9. 依赖与构建

- Go：`go.mod` 与 `go.sum` 固定，CI 执行 `go mod verify`；工具链固定为 1.26.10（`GOTOOLCHAIN=local`）；核心 `reporting/` 只依赖标准库（CI 检查）。
- Node 只用于开发与测试：版本精确固定，`package-lock.json` 锁定，`npm audit` 为 0（`minimatch` 用 `overrides` 固定在已修复的版本，原因写在 `eslint.config.mjs`）。控制台运行时不加载第三方代码。
- Typst 与字体按 SHA-256 固定（`scripts/fetch_pdf_tools.py`），服务端启动时再核对一次可执行文件。
- CI：第三方 action 按完整提交 SHA 固定，令牌只读，不用仓库密钥；容器镜像（PostgreSQL、S3 兼容服务、veraPDF）按摘要固定；PDF 检查的 Python 依赖用 `--require-hashes` 安装。

## 审计（S12-B，ADR 0018）

- 要成立的：发布、撤回与正式出具在执行前写入审计，写不进就拒绝（503 `AUDIT_UNAVAILABLE`）；其余操作执行后尽力记录结果；审计只增不改。
- 代码：`transport/httpapi/api.go`（`authenticated` 中的 `AuditAction` 与记录）、`storage/postgres/audit.go`、迁移 012（行级安全：本身份读写自己的事件；`reporting.audit = 'tenant'` 时只读同租户全部事件，服务端仅为管理员设置）。
- 测试：`TestAuditRecordsActionsAndListsThem`、`TestPostgresAuditContract`、行级安全测试 `the_audit_is_read_by_its_identity_or_an_administrator_and_never_rewritten`。
- 已知不覆盖：审计不记录读取查询与预览；审计的保留期由运营方在平台外决定。

## 团队共享空间（S12-C，ADR 0018）

- 要成立的：团队模板只在本租户内可见；保存者不能发布自己保存的版本（审批）；没有人能以团队身份登录。
- 做法：共享空间是保留主体 `~team` 的所有者，行级安全仍按租户与发行方隔离（与任何身份的行相同）；租户内谁能读、改、发布由服务端角色决定。每个版本记录保存者的摘要（`reporting.ActorDigest`），接口只回答 `saved_by_me`。
- 代码：`transport/httpapi/private_documents.go`（`docSpace`、`mountSpacedDocuments`）、`privatedocs.PublishAs`、`issuance/issuer.go`（团队模板的发布核对）。
- 测试：`TestTeamSpaceIsSharedWithinTheTenantAndPublicationIsAnApproval`、`TestPublicationOfASharedVersionIsAnotherPersonsApproval`、DOM S12-C。
- 报表（ADR 0031）与看板（ADR 0039）的团队空间是同样的做法，另有两条：没有发布的版本只有设计者和发布者读得到；一张看板只在来源此刻给这个人的目录里有它的数据集版本和它用到的每一列时才列出。测试：`TestTheTeamsDashboardsAreReadOncePublishedByAColleague`、DOM ADR 0039。
- 已知不覆盖：表格样式没有团队空间；团队成员没有分组。
## 定时报表与投递（S16-A，ADR 0020）

- 要成立的：定时运行以所有者当时生效的绑定提交与本人相同的快照/导出作业（同一准入、配额与来源产品授权）；绑定被移除、产品被移除、缺少 `viewer` 角色或来源拒绝时运行被拒绝；同一触发时刻在多台服务器上只运行一次；投递只含编号与结果，不含报表数据，用环境变量中的密钥做 HMAC-SHA256 签名，只投 https（测试可用回环 http），不跟随重定向；投递端点由部署配置，没有任何接口可以读写它；定时任务从不正式出具。
- 代码：`reporting/schedule.go`、`reporting/scheduler.go`、`delivery/webhook/webhook.go`、`identity/accessjwt`（`Bound`）、`storage/postgres/schedules.go`、迁移 013（行级安全同 007）、`transport/httpapi/schedules.go`。
- 测试：`TestAScheduledRunActsAsItsOwnerNow`、`TestSchedulersOnOneStoreRunAnOccurrenceOnce`、`TestPostgresScheduleContract`、行级安全测试 `schedules_and_runs_are_their_identitys_and_the_schedulers`、`delivery/webhook` 的签名与重定向测试、`TestTheServerRunsSchedulesAndDeliversThem`（日志中不出现端点、密钥与报表名称）。
- 已知不覆盖：投递至少一次（接收方按运行编号去重）。邮件见 S16-B 一节，按租户的端点与运行记录的保留期见 S16-C 一节。

## 按租户的推送端点与运行记录的保留期（S16-C，ADR 0020 第二次修订）

- 要成立的：列出的租户，其运行的通知只发到它自己的端点，绝不发到别的端点，端点拒收或不可达时也一样；没有列出的租户发到部署的端点，没有就不发。每个端点用自己的密钥签名，任何两个端点的密钥不能相同（启动时比较内容，不只比较变量名），否则一个接收方可以冒充另一个。配置里的租户必须是某个连接的租户，写错名字会被拒绝，不会让真正的租户落到部署的端点。管理员只看得到自己租户的端点主机，以及它是不是自己的；看不出别的租户有没有。日志只写端点的种类（`tenant`、`default`），不写地址、主机和租户。没有任何接口可以读写端点。
- 保留期：只有清理角色能删运行记录，服务器的角色仍不能删除；待投递的、没有结束的、未删除日程的最新一次运行不删；审计里的 `schedule.run` 不受影响。天数先按整数核对范围再换算，过大的数不会变成很短的保留期。
- 代码：`delivery/webhook/tenants.go`、`delivery/delivery.go`、`reporting/scheduler.go`、`server/config.go`（`validateWebhook`、`webhookFor`）、`server/server.go`、`server/admin.go`；`storage/postgres/sweep.go`（`runGoes`、`scheduleGoes`）、`storage/postgres/production.go`、迁移 027、`storage/memory/schedules.go`。
- 测试：`TestANotificationGoesToTheEndpointOfItsTenantAlone`、`TestACompositionByTenantIsRefused`、`TestEachTenantsRunsAreDeliveredToItsOwnEndpointAlone`、`TestTheEndpointsNeedTheirSecrets`、`TestTheEndpointsOfTheTenants`、`TestTheRetentionOfTheRuns`、`TestPostgresScheduleContract` 与 `TestMemoryScheduleContract`（保留规则与并发清理）、清理角色与应用角色的权限测试（`integration/migrate_test.go`）。
- 已知不覆盖：滚动重启时，还没有停下的旧进程仍按旧配置投递（docs/OPERATIONS.md “Scheduled reports” 写明怎么避免）；直连来源与 HTTP 来源的 `auth_env` 可以指名任何环境变量，包括这里的密钥，这是运维自己写的配置。

## 邮件投递（S16-B，ADR 0020 修订）

- 要成立的：邮件与 webhook 携带同一通知，只是写给人看：计划名称（收件人就是写下它的所有者）、触发时刻、结果与代码、运行与计划编号、控制台链接；不含任何行、查询、附件或文件内容——文件只能在平台内以本人权限读取。收件地址只来自绑定文件的 `email`（一个地址，加载时验证；没有就不寄，也不记录异常；同一身份多条绑定的不同地址至多四个），没有任何接口能读写它，通知里也不带它。SMTP 密码只来自环境变量 `REPORTING_SMTP_PASSWORD`（有 `username` 才要求，没有则拒绝），只经 TLS 或回环地址以 PLAIN 发送；STARTTLS 为必需，不提供 STARTTLS 的服务器什么也收不到（`starttls: false` 只允许配合 `loopback_plain` 寄到回环 IP，供测试）。主题整体按 RFC 2047 编码、正文 base64，所以人写的名称不会原样进入任何邮件头。日志只有投递者的字、结果与编号，不出现地址、名称、正文或密码。两个投递者都配置时，一次尝试两者都试、任一失败即按同一策略重试，所以邮件也可能收到两次（运行编号在 `X-Reporting-Delivery` 头里）。
- 代码：`delivery/email/email.go`、`delivery/delivery.go`（`Multi`）、`identity/accessjwt`（`Binding.Email`、`Emails`）、`server/files.go`（`email` 字段）、`server/config.go`（`schedules.email`）、`server/lifecycle.go`（按投递者记日志）。
- 测试：`TestEmailsAreTheBindingsAddresses`、`delivery/email` 的配置、报文、收件人、STARTTLS 与凭据、回复码测试（进程内伪 SMTP 服务器）、`delivery` 的扇出测试、`TestTheServerMailsARunsEndToTheOwnersAddressFromTheBindings`（日志中不出现地址、名称、端点与密钥）、`TestTheEmailAloneAndWithoutAnAddressAndItsPassword`。
- 已知不覆盖：SMTP 服务器证书按主机的系统根证书校验，没有 `ca_file`；不支持 SMTPUTF8 地址；管理员视图不显示邮件配置与地址。

## 管理员只读视图（S18-B）

- 要成立的：只有本租户的管理员能读；只读；不出现任何密钥、适配器选项、密钥标识以外的密钥材料，推送地址只出现主机。
- 做法：`/admin/` 下的每条路由（含读取）都要求 administrator 角色（`RequiredRole`），拒绝记入审计；视图按调用者的租户构造，返回别的租户即完整性失败；
  服务器在重新加载锁下读取生效的绑定。
- 代码：`transport/httpapi/admin.go`、`server/admin.go`、`cmd/reporting-demo`（`demoAdminView`）。
- 测试：`TestTheAdministratorsViewIsTheAdministratorsAlone`、`TestTheServerShowsTheConfigurationInForceToAnAdministrator`（推送地址的路径、查询与签名密钥、
  适配器选项都不出现）、DOM S18-B。
- 已知不覆盖：没有写入（ADR 0021 提议，未决定）；管理员看得到本租户每条绑定的主体与客户端标识，这是有意的。

## 通用来源适配器与来源协议（S19-A，docs/SOURCE_HTTP_PROTOCOL.md）

- 要成立的：来源产品通过固定协议接入后，平台的任何保证都不变——来源决定每次读取；来源的回答在验证通过之前不进入平台；来源不可用、超时或越出协议都关闭披露；凭据、来源地址与回答内容不进日志、错误与响应。
- 做法：只用 HTTPS（TLS ≥ 1.2；`ca_file` 替换系统根证书即固定 CA；可选 mTLS），`http://` 只允许回环 IP 且需 `loopback_http`；不跟随重定向，不读环境代理；每个请求有超时（默认 10 秒，至多 60 秒）、请求 1 MiB、回答至多 1 MiB 的上限；回答用 `reporting.DecodeStrict` 严格解码（未知字段、大小写不同、`null`、重复键、尾随数据都拒绝）。每个回答都对照所问逐项验证：目录形状（`ValidateQuery`）、读取的查询摘要、数据集、公司、时区、币种政策、水位与 15 分钟内的到期、来源担保的范围到期时间（S25-B2：规范时间、不早于读取到期、不晚于 9999 年；晚于读取到期的只从声明了 `kept_results` 的连接接受，否则整个读取不通过）、页的引用/摘要/水位、行宽与每格类型、合计（`ValidateSourcePage`）、游标长度与前进、授权与作废只认 `true`、预留号码与时间。验证不过即 `INTEGRITY_FAILURE`，不转交；超时、5xx、401、重定向即 `AUTHORITY_UNAVAILABLE`；错误码是封闭集合，码与状态不符即完整性失败。请求总带完整来源上下文，别人上下文的读取在本地就拒绝、不发出。错误文本固定，只含操作、原因与请求编号。凭据只来自 `auth_env` 指名的环境变量，选项里不能出现密钥字段（配置的密钥名检查覆盖 `options`）。
- 平台也可以作为客户端向产品的授权服务器取得访问令牌（S27-A，ADR 0029）：密钥来自 `client_secret_env` 指名的环境变量，只以 HTTP Basic 发给 `token_url`；令牌只在内存里，只发给 `base_url`。令牌端点与来源各用各的 CA，同样只用 HTTPS、不跟随重定向、有超时；回答至多 64 KiB，只读三个字段，不合格就当作没有令牌（`AUTHORITY_UNAVAILABLE`），错误里除状态码外不含回答的任何内容。同一连接同一时刻只问一次；到期前一分钟（短的提前十分之一）换新；来源答 401 就丢弃，不重发原请求。配置文件的密钥名检查为这五个不含密钥的选项名逐个放行，相近的名字仍然拒绝。
- 代码：`adapters/httpsource/credential.go`（`tokenSource`）、`adapters/httpsource/httpsource.go`（`call`、`refusal`、`validDataset`、`PrepareRead`、`ReadPage`、`Authority`）、`adapters/httpsource/protocol`、`reporting/validation.go`（`ValidateSourcePage`）、`server/registry.go`（`DefaultRegistry`，`http` 不是模拟器）。
- 测试：`TestEveryStatusMapsToItsPlatformError`、`TestAnswersThatDoNotVerifyAreIntegrityFailures`、`TestARedirectIsNeverFollowed`、`TestAnAnswerOverTheBoundIsRefused`、`TestASlowSourceIsUnavailableWithinTheTimeout`、`TestMutualTLSAndAPinnedCA`（含 TLS 1.1 被拒）、`TestTheConfigurationIsCheckedAndNeverShown`、`TestAReadOfAnotherContextIsNeverSent`、`TestTheRequestCarriesTheContextTheCredentialAndARequestID`、`TestMemoryContractOverHTTP` 与 `TestPostgresContract/over_http`（整套合同经协议运行）、`TestDocumentAuthorityOverHTTP`（出具授权一致性套件经协议运行）、`TestTheShippedRegistryServesAnHTTPSourceEndToEnd` 与 `TestABadHTTPConnectionRefusesTheStartAndIsNeverShown`（日志与拒绝中不出现凭据与地址）、`cmd/reporting-source-check` 的测试；范围担保（S25-B2）：`TestAScopeThatDoesNotVerifyIsAnIntegrityFailure`、`TestAScopeIsTakenOnlyFromAConnectionThatDeclaresKeptResults`、`TestAReadCarriesTheScopeTheSourceVouchesForAndComesBackUnchanged`、`TestAConnectionThatDoesNotDeclareKeptResultsTakesNoVouchedRead`；取得令牌（S27-A）：`TestATokenThatCannotBeObtainedIsAnUnavailableSource`、`TestARefusedTokenIsDropped`、`TestATokenIsRenewedBeforeItExpires`、`TestOneRequestForATokenAtATime`、`TestEachHostHasItsOwnRoots`、`TestTheOptionsOfAClientAreCheckedAndNeverShown`、`TestTheShippedServerObtainsItsBearerAsAClient`、`TestTheOptionsOfAClientMayBeInTheFile`。
- 审查时看：协议只证明“这是平台”，代表谁看 context——来源产品必须在服务端映射 subject 并以自己的当前授权判断（`reporting-source-check` 的 C3、C4、R7–R10 检查，但只能抽查）；服务凭据泄露等于可以以平台身份为任意 context 发请求，所以凭据只给这一个产品、按产品分开、经 mTLS 更好。
- 已知不覆盖：没有对真实产品端点测过；没有请求签名或防重放（依赖 TLS 与短时读取）；来源侧的限速与配额是产品自己的。（`Evidence.DataClass` 曾是核心固定值 `contract-simulator`；S08-A 起它是适配器自己的说法，经本协议读取的结果标注为 `business-data`，见“数据类别”一节。）

## 公司目录（S19-B，ADR 0015，docs/S19B_SCOPE.md）

- 要成立的：目录只是建议，不是授权——`PrepareRead` 与 `AuthorizeCurrent` 对每次读取的判断与没有目录时完全一样；公司名称只经线路到达控制台，平台不存、不跨请求缓存、不写日志（冻结的读取仍只有公司 id）；目录回答不过验证就不转交；没有该能力的适配器与没有声明该能力的连接什么都不变。
- 做法：`reporting.CompanyDirectory` 是可选接口（与 `DocumentAuthority` 同一模式）；`Service.ListCompanies` 用与目录（catalog）相同的连接解析与拒绝，适配器不实现即答 `supported:false`，实现则回答须过 `ValidateCompanyList`（至多 1000 项、id 与 name 各 1–128 字节 UTF-8 且无控制字符、不空白、id 不重复，否则 `INTEGRITY_FAILURE`）。`GET /companies?integration_id=…` 只答三个键，viewer 角色，`Cache-Control: no-store`，不进审计（读）。`http` 适配器只在连接声明 `companies: true` 时才是目录、才会请求 `POST /reporting-source/v1/companies`，回答同样严格解码并以同一规则验证；来源拒绝按协议的错误表映射。模拟器只列当前授权（grant）里的公司，`company_other` 依旧被读取拒绝。
- 代码：`reporting/types.go`（`CompanyDirectory`、`Company`、`CompanyList`、`CompanyDirectoryAnswer`）、`reporting/validation.go`（`ValidateCompanyList`、`plainText`）、`reporting/service.go`（`ListCompanies`）、`transport/httpapi/api.go`（`GET /companies`）、`adapters/httpsource/httpsource.go`（`listCompanies`、`Directory` 及其出具形态）、`adapters/httpsource/sourcetest`（`companies` 路由）、`adapters/contractsim/companies.go`、`adapters/contractsim/pgsource`。
- 测试：`TestACompanyListIsVerifiedFailClosed`、`TestListCompaniesAnswersTheDirectoryOfTheProduct`、`TestTheSimulatorListsTheGrantsCompaniesWithNames`、`TestTheDirectoryIsDeclaredByTheConnection`、`TestASourceWithoutTheDirectoryIsUnsupportedWhenDeclared`、`TestACompanyListThatDoesNotVerifyIsAnIntegrityFailure`、`TestTheDirectorysRefusalsAreTheProtocols`、`TestTheServiceListsCompaniesThroughTheProtocol`、`TestTheCompaniesRouteAnswersTheThreeShapes`、`TestTheCompaniesRouteIsAViewers`、合同场景 `company_directory_lists_the_grant`（内存、经协议、PostgreSQL）与 `company_directory_lists_the_stored_grant`、`TestTheShippedRegistryServesAnHTTPSourceEndToEnd`、`cmd/reporting-source-check` 的 D1–D2。
- 审查时看：名称是披露给已被来源接纳的主体的、与目录列标签同类的数据；真实产品声明 `companies: true` 前应通过 `reporting-source-check -companies`，并确认列表确实按当前授权过滤（D2 只能抽查）。
- 已知不覆盖：控制台的选择器（S09-D）尚未实现，`partial` 与超限的界面行为由它负责；没有对真实产品测过。

## 已发布的筛选与排序（S20-A，ADR 0023，docs/S20A_SCOPE.md）

- 要成立的：筛选值是用户输入并到达数据源的第一种数据，但平台不开放任何表达式——能筛选的字段、允许的算子、能排序的字段与方向都由目录声明（白名单），查询只能在声明之内；平台只校验、规范化并下传，从不求值，也不改变来源的授权；查询摘要（`query_hash`）覆盖筛选与排序，所以证据与幂等仍成立；没有声明的数据集与之前完全一样。
- 做法：`Dataset.Filters`/`Dataset.Sorts` 由 `ValidateQuery` 先校验声明本身（字段是数据集的列、算子来自封闭集合且与列类型相容、`values` 至多 64 项各 1–128 字符、至多 16 条筛选与 8 个排序键；不合法即 `INTEGRITY_FAILURE`，目录不转交），再把查询钉在声明上（至多 16 条筛选、3 个排序键；字段、算子、方向、`required`、值的形状——按列类型与算子逐个校验，`in`/`between` 的多值只接受一种 JSON 字符串数组写法——越出即 `UNSUPPORTED_COMBINATION`，422）。`Normalize` 按（字段、算子、值）排序筛选、保留排序键顺序，摘要因此不依赖书写顺序；未筛选查询的摘要字面值不变（测试钉住）。值作为字符串原样下传，`http` 适配器把目录声明当作回答的一部分严格验证；模拟器在内存中以精确比较（`big`）与稳定排序实现，合计按筛选后的行计算。
- 代码：`reporting/types.go`（`FilterSpec`、`SortSpec`）、`reporting/filters.go`（算子集合、边界、`OperatorFits`、`FilterValues`、`ValidFilterValue`、`CompareValues`）、`reporting/validation.go`（`ValidateQuery`、`Normalize`）、`adapters/contractsim/narrow.go`、`adapters/httpsource/httpsource.go`（目录声明的验证）、`adapters/httpsource/conformance/narrowing.go`（F1–F6）。
- 测试：`TestTheDeclarationIsValidatedLikeAColumn`、`TestEveryOperatorAndTypeTakesWellFormedValuesOnly`、`TestAQueryIsHeldToTheDeclaration`、`TestNormalizeOrdersTheFiltersAndKeepsTheSortOrder`、`TestTheQueryHashCoversTheFiltersAndIsUnchangedWithoutThem`、`TestFilterValuesReadsTheOneFormThePlatformValidates`、`TestTheServiceRunsAFilteredAndSortedQuery`、`TestCompareValuesIsExactForNumbersAndTextualOtherwise`、`TestTheFixtureAppliesEveryDeclaredFilterAndTotalsTheNarrowedRows`、`TestTheFixtureSortsStablyAndTheSameAcrossPages`、`TestTheSimulatorRefusesWhatItsVersionDoesNotDeclare`、`TestTheCatalogCarriesTheDeclaredFiltersAndSorts`、`TestTheProtocolCarriesTheDeclaredFiltersAndSorts`、`TestQueriesAndSnapshotJobsTakeDeclaredFiltersAndRefuseTheRest`、`cmd/reporting-source-check` 的 F1–F6（声明被遵守、未声明的字段/算子/方向被拒、合计按筛选后的行）。
- 审查时看：来源产品收到的筛选值是不可信输入，必须参数绑定、绝不拼接进 SQL 或表达式——这是协议文档对来源的要求，`reporting-source-check` 的 F 规则只能验证行为（声明被遵守、越界被拒），验证不了实现方式；接入真实产品时要看它的代码。平台侧的 `required` 筛选是来源要求的最小范围（如必须给日期区间），不是授权，授权仍是 `PrepareRead`/`AuthorizeCurrent`。
- 已知不覆盖：控制台的筛选面板（S20-B）尚未实现（导出里的筛选与排序见下一节，S20-C）；没有对真实产品测过；`/queries` 与 `/snapshot-jobs` 的 64 KiB 请求体上限未动。

## 导出说明查询范围（S20-C，ADR 0023 决定 6，docs/S20C_SCOPE.md）

- 要成立的：筛选值是用户输入，现在被写进导出文件——它只能作为数据出现，不被求值，不成为公式或排版指令；导出只陈述冻结查询里的筛选与排序，不应用它们（行与合计仍是来源给出的）；PDF 里的文字有上限且不静默截断；不带筛选与排序的导出不变（PDF 逐字节，工作簿只多一行）；错误与日志不带字段名与取值。
- 做法：`ScopeOf` 从冻结快照的查询读取筛选（规范化顺序）与排序，`in`/`between` 的多值只经核心的 `reporting.FilterValues` 解码；再按核心规则（条数上限、`OperatorFits`、`ValidFilterValue`、`between` 升序、方向）对照冻结的列核一遍，不符即 `INTEGRITY_FAILURE`，什么都不写。工作簿：`Metadata` 末尾的每个单元格都用 `SetCellStr` 写成文本（以 `=` 开头的取值不是公式，项数也是文本），超过单元格容量的文字拒绝而不截断。PDF：文字只进入 `data.json`（`scope` 键，每个元素是服务端排好并量过的一行），模板只把各行换行拼接；每个字符都按字体核对，缺字即 `UNSUPPORTED_COMBINATION`，与表格取值相同，被上限挡在页面之外的部分也核对；筛选句至多 6 行、排序句至多 2 行，放不下时写明总数、列出放得下的完整条件并指向快照的查询与工作簿的 `Metadata` 表；每页页脚在快照编号旁写明筛选与排序的项数。可能被误读的取值（首尾空白，或含句子自身使用的标点）加引号，取值本身不变。
- 代码：`export/present/scope.go`、`export/xlsx/writer.go`（`scopeRows`）、`export/pdf/scope.go`（`scopeBlock`、`scopeSentence`、`lines`）、`export/pdf/layout.go`、`export/pdf/template.typ`。
- 测试：`TestScopeOfRefusesWhatAFrozenQueryCannotHold`（错误不带取值）、`TestTheMetadataSheetSaysTheScopeOfTheQuery`（文本单元格、无公式）、`TestAScopeTheWorkbookCannotSayIsRefused`、`TestAWorkbookWithoutFiltersOrSortIsWhatItWasButForTheScopeRow`、`TestTheScopeLinesAreBoundAndSayWhenTheyContinue`、`TestTheScopeIsCheckedAgainstTheFontsAndTheColumns`、`TestLinesFillGreedilyAndLoseNothing`、`TestTypstLaysOutDocuments`（`plain_golden` 与 `filtered_*`：CI 的检查脚本从 PDF 读回范围文字，veraPDF 校验）、`TestAFilteredSnapshotsWorkbookSaysItsScope`。
- 审查时看：取值在 PDF 里是页面文字、在工作簿里是文本单元格，两处都不经过任何解释器；`template.typ` 对 `scope` 只做换行拼接，没有 `eval`。
- 已知不覆盖：控制台的筛选文字（S20-B）；经布局导出的 PDF 的范围文字只由 veraPDF 与构建数据的测试覆盖（检查脚本没有布局模式）；没有接口返回快照的查询，PDF 里“见本快照的查询”目前只能在同一快照的工作簿导出里读到全部条件。

## 数据类别（S08-A，ADR 0012 决定 6，docs/S08A_SCOPE.md）

- 要成立的：结果的数据类别（`evidence.data_class`）说明数据从哪里来，只有四个取值：`contract-simulator`、`manual-entry`、`business-data`、`direct-read`（S31-A，平台用只读账号直接读取数据库）；它是连接的适配器自己的说法，不是平台的固定值，也不是来源经协议能声明的；模拟器或手工录入的数据不会被标成来源产品数据，来源产品的数据不会被标成模拟数据；已冻结的快照保留冻结时的类别；存储里出现集合之外的词即完整性失败，绝不原样印出。
- 做法：可选接口 `reporting.ClassedAdapter`（`DataClass() string`，与 `DocumentAuthority`、`CompanyDirectory` 同一模式），不实现即 `business-data`。`NewService` 在建立时读一次并拒绝集合之外的词；`collect` 把该连接的词写进证据；`ValidatePublication`（两个存储的发布都调用）与每次读取快照（`Service.snapshot`：分页、导出、出具、预览用的快照）都要求证据里的词在集合内，否则 `INTEGRITY_FAILURE`。导出：PDF 页脚与工作簿 `Metadata` 的 `data_class` 行按类别取固定文字（模拟器的文字与之前逐字相同），集合之外的词在排版与写表之前就被拒绝。目录：`GET /catalog` 的每个条目带 `data_class`，由平台按连接填写；它不是 `reporting.Dataset` 的字段，来源协议也没有这个字段（`http` 适配器严格解码，未知字段即完整性失败），所以来源无法自己声明。生产服务器：自称模拟器（`IsSimulator()`）或类别为 `contract-simulator` 的适配器都需要 `allow_simulator`；自称模拟器却不说 `contract-simulator` 的适配器、以及说出集合之外的词的适配器，都拒绝启动（固定文字，只带配置里的连接与适配器名）。因此响应头为 `X-Reporting-Data-Class: business-data` 的服务器没有类别为 `contract-simulator` 的连接。
- 代码：`reporting/dataclass.go`、`reporting/service.go`（`NewService`、`collect`、`DataClass`、`snapshot`）、`reporting/repository_contract.go`（`ValidatePublication`）、`adapters/contractsim`（`Simulator.DataClass`、`pgsource.Source.DataClass`）、`adapters/httpsource/sourcetest/remote.go`、`server/registry.go`（`isSimulator`、`classAgrees`）、`export/pdf/layout.go`（`dataClasses`）、`export/xlsx/writer.go`（`DataClassNotes`）、`transport/httpapi/api.go`（`catalogEntry`）。
- 测试：`TestTheDataClassIsTheAdaptersWord`、`TestNewServiceRefusesAnAdapterThatSaysAnotherWord`、`TestAStoredSnapshotKeepsTheWordItWasFrozenWith`、`TestStoredEvidenceIsHeldToTheClosedSet`、`TestTheFooterPrintsTheDataClassOfTheSnapshot`、`TestTheMetadataSheetSaysTheDataClassOfTheSnapshot`、`TestTheCatalogAndTheEvidenceSayTheDataClassOfTheConnection`、`TestAResultSaysItsAdaptersDataClassUnderTheServersHeader`、`TestStartRefusalsNameTheStepAndCarryNoSecret`（适配器的两种说法不一致或类别未知时拒绝启动）、`TestTheAdapterSaysNoDataClassAndTheReferenceCompositionPassesTheWrappedOneOn`、`TestTheShippedRegistryServesAnHTTPSourceEndToEnd`（经协议读取即 `business-data`）、合同场景 `the_evidence_says_the_adapters_data_class`（内存、经协议、PostgreSQL）、`TestTypstLaysOutDocuments`（`plain_golden`：模拟器的 PDF 逐字节不变；`class_manual`、`class_business`：CI 的检查脚本从页脚读回类别文字）。
- 审查时看：类别是适配器的自我声明，平台无法验证其真实性。只包住 `reporting.Adapter` 接口的包装会隐藏被包装者的说法（与隐藏 `IsSimulator` 相同），数据随之被标为 `business-data`；所以随发行版注册的只有平台自己的 `http` 与 `direct` 适配器，宿主注册表里的适配器及其包装是宿主自己要审查的代码。`business-data` 的文字只说“来源产品数据”，不声称数据真实。
- 已知不覆盖：`manual-entry` 目前没有适配器（S08-B）；控制台从 S31-C 起在能力页逐个产品显示目录里的 `data_class`，页眉的标记按服务端的 `profile` 与生产准入显示；单据模板的预览与正式出具的文件不印数据类别（此前也不印）。

## 缺失值、时刻与可加性（S26，ADR 0028）

- 要成立的：数据里多了一种“没有值”和一种新类型之后，平台仍然不把没有核对过的东西显示、筛选、相加或印到正式单据上；没有值不会变成零、空文本或“都一样”；对平台不能相加的数字，平台不给出一个看似合计的数字。
- 做法：一格是自己的类型（`reporting.Cell`），不是裸字符串，取值必须先问有没有值。`null` 只在声明了 `nullable` 的列里、只在一格、指标合计与分组键的位置上接受，别处的 `null` 照旧拒绝整个请求或回答。时刻只有一种写法（UTC、到秒），时区必须是有名字的 IANA 时区；两样在来源回答、筛选值、存储读回三处都核对。单据里一组的各行不一致（包括有的有值、有的没有）仍以 `INCONSISTENT_GROUP` 拒绝，不挑一个。小计、分组合计、承前过次与饼图只对声明 `sum` 的指标做；模板用了别的指标，以 `NOT_SUMMED` 拒绝，回答只带元素与列的名字，不带值。规则在保存、发布、绑定时检查；列出与打开旧模板不拒绝，生成时会再查一次。
- 代码：`reporting/cell.go`、`reporting/instant.go`、`reporting/validation.go`（`ValidateSourcePage`）、`doctemplates`（绑定与分组）、`export/present`、`export/pdf`、`export/xlsx`、`console/assets`（时刻的显示与换算）。
- 测试：`TestANullIsAValueOfANullableColumnAlone`、`TestTheStrictDecoderTakesANullOnlyWhereACellIs`、`TestACellWithoutAValueGetsInNowhere`、`TestAnAbsentValueMatchesNullAlone`、`TestAnInstantHasOneText`、`TestAMetricSaysWhetherItMayBeSummed`、`TestAGroupSumNeedsADeclaredSum`、`TestADocumentTableAddsOnlyDeclaredSums`、`TestTheRowsWithoutAValueAreAGroup`、`TestAnUndeclaredAbsentValueIsRefusedBehindTheReferenceSource`、合同场景 `absent_values_are_kept_as_they_are` 与 `instants_and_declared_sums_are_kept_as_they_are`（内存、经协议、PostgreSQL）、`cmd/reporting-source-check` 的 R13、R14。
- 审查时看：新的显示或计算是否先问有没有值；新的相加是否先看 `aggregation`；正式单据上留空的地方，是否能与“值就是空文本”区分——纸上两者都是空白，只有工作簿的 `Metadata` 与平台的结果表分得清，单据设计者需要知道这一点。
- 已知不覆盖：平台不能判断声明是否属实。产品把单价声明成 `sum`，平台就会相加；检查器只核对合计等于各行之和，对账仍是产品负责人的事（上线清单第 18 项）。

## 保留到读取之后的结果（S25，ADR 0026）

- 要成立的：平台保存业务数据的时间变长了（导出文件与定时报表的数据默认 7 天，正式出具的文件默认 10 年），谁能看不能因此变宽。读取过期之后的每一页数据、每一次下载仍问来源产品当前的权限是否覆盖当时冻结的整个范围；来源拒绝即拒绝，来源问不到也拒绝，绝不退回到“只凭是本人的”。平台不自作主张保留：要来源为这次读取担保范围，**并且**运营方在连接上声明 `kept_results`；保留的时间不晚于担保的时间。
- 做法：三个时间分开——读取（至多 15 分钟）、来源担保的范围、平台保留的结果。结果的期限在受理任务时定下（`KeepUntil`），发布时两个存储都按它核对。保留的文件自带冻结的查询与读取，不依赖已经过期的快照。披露前依次检查：是本人的（行级安全）、产品仍绑定、结果自己的期限没过、来源现在授权、字节与摘要一致。担保到期之后不再问来源，也不再提供。出具仍要求读取本身有效，因为产品要用它冻结的行核对。没有声明的连接上，带担保的读取整个拒绝（`INTEGRITY_FAILURE`）。
- 代码：`reporting/service.go`（`currentScope`、`validScope`、`authorizeJob`、`snapshot`、`artifact`、`Download`）、`reporting/repository_contract.go`（`ValidateAdmission`、`ValidatePublication`）、`adapters/httpsource/httpsource.go`（`PrepareRead` 对 `scope_expires_at` 的核对）、`storage/postgres` 的清理与 `jobs.source_expires_at`。
- 测试：`TestMemoryLifetimeContract`、`TestMemoryLifetimeContractOverTheProtocol` 与 PostgreSQL 上的同一套（`integration/lifetime_test.go`），其中 `after_the_scope_the_source_is_not_asked`、`a_kept_snapshot_is_read_and_exported_after_its_read_and_not_issued_from`、`a_kept_issued_document_that_is_cancelled_is_no_longer_handed_out`；`TestAKeptFileWhoseRowDoesNotAgreeWithItsBasisIsNotServed`、`TestAKeptFileIsMadeOnlyFromTheSnapshotOfTheReadItsJobFroze`、`TestAConnectionThatDoesNotDeclareKeptResultsTakesNoVouchedRead`、`TestAConnectionThatDeclaresKeptResultsServesAnExportAfterItsRead`（整个服务端、真实时钟）、`TestAScopeThatDoesNotVerifyIsAnIntegrityFailure`。
- 审查时看：每条披露路径是否都经过 `snapshot` 或 `artifact`，没有新的旁路；产品交付的“自己的测试”（读取过期后撤权即拒绝）是否真的做了——平台的检查器等不到读取过期，这一点只有产品能证明（docs/REAL_SOURCE_ONBOARDING.md，上线清单第 20 项）。
- 提前清除（S33-A）：`reporting-migrate erase` 以清理角色运行，应用角色仍然不能删除。范围必须写明租户、发行方，以及人、产品或“整个租户”；SQL 里每条语句都带同一段范围条件（`storage/postgres/erase.go` 的 `eraseIn`）。五个只差一个名字的归属者各自剩下什么，由 `TestDurablePostgresContract/erasures` 用写死的数目核对。输出与拒绝信息不带人名或编号；记录 `erasures` 带人名，只有工作者范围能看见。审查时看：以后新增保存业务数据的表，是否也进了清除。
- 已知不覆盖：提前清除够不到备份、对象存储的旧版本和人们已经下载的文件，从旧备份恢复后要重做；静态加密靠运营方的数据库与对象存储；备份里的数据按备份自己的期限留存；人员离开后，他名下保留的正式单据没有别人能在平台上读到（ADR 0026 决定 9）；法律保留（legal hold）没有做。

## 报表（S28，ADR 0031）

报表是文档，不是权限。要看的是：它会不会让人看到本来看不到的数据，以及草稿和别人的报表会不会漏出去。

- **谁能看见。** 已发布的团队报表对能运行它的人可见：绑定了产品，且产品的目录此刻对这个人有那个数据集版本。目录每次都重新询问，不缓存。没有绑定、被产品拒绝的，列表里不提；产品不应答的，只说产品名。`transport/httpapi/reports_test.go` `TestASharedReportIsSeenByWhoeverCouldRunIt`。
- **固定的筛选不是限制。** 报表作者写死的公司或筛选只是方便；能查这个数据集的人仍可在工作台里问其余的行。要限制行，只能靠来源的授权。不要把“报表里固定了公司”当作隔离手段。
- **草稿。** 团队空间里没有发布的版本，只有 `designer` 与 `publisher` 能读；其他人得到 `AUTH_ROLE_DENIED`，并记入审计。
- **第二个人。** 保存过这个版本、或保存过它所钉的模板版本的人，都不能发布。没有保存者记录的版本谁也不能发布。`TestAReportIsAcceptedAgainstItsDatasetItsTemplatesAndTheDeployment`。
- **存储。** 三张表都有行级安全，没有 worker 策略；版本与发布记录只能追加，应用角色没有 `UPDATE`。`integration/reports_test.go`（合同测试以应用角色在行级安全下再跑一遍）。
- **运行（S28-B）不是另一条读数据的路。** 参数解析成一个查询，以读者自己的身份建快照；来源照常逐次授权，配额、行数上限、保留期都一样。报表导出只接受读者自己的、且确实是这张报表的运行。`transport/httpapi/report_runs_test.go`。
- **参数值是数据。** 任务记着用什么参数运行过（可能是客户编号），只有任务的主人看得到。保留期清除查询时一并清除参数，只留下运行过哪张报表；没清干净的任务读取时按完整性失败处理。`integration/retention_test.go` 在两种存储上各跑一遍。
- **拒绝信息**只有原因与位置，没有值。报表里固定的值（例如客户编号）对能打开它的人可见，设计者应当知道这一点。

## 直接读取数据库与接口，人工维护的数据表（S31-A、S31-B、S31-D、S31-E、S31-F，ADR 0032、ADR 0012）

按协议接入时，平台每次都问来源“这个人能不能看这些行”。直接读取没有人可问，所以这里多了四样要审查的东西：一份业务数据库的凭据、一个拼语句的程序、一份决定谁看哪些行的名单、对业务库的负载。

- **要成立的**：账号只能读；请求里的任何文字都不会成为 SQL；每个人只拿到名单里公司的行，名单之外与没有归属的行只给 `*`；名单收窄后，下一页、下一次下载、下一次定时运行就停；数据与定义不符时整次失败，不舍入、不猜；拒绝、日志与接口不带数据值、地址、账号或数据库自己的文字。
- **账号**（`adapters/direct/pgsql/backend.go`）：启动时与每次读取前（五分钟内查过则不重复）查账号能做什么，而不是运维说它是什么：超级用户、能建角色或库、复制、属于能写或能执行程序的内置角色、拥有或可写系统之外的任一关系（含单独一列的授权、`PUBLIC` 的授权、通过 `SET ROLE` 能得到的）都拒绝。之外每次读取都在 `REPEATABLE READ READ ONLY` 事务里，会写的视图函数也写不成。测试：`TestAnAccountThatCanWriteIsRefused`、`TestTheTransactionCannotWrite`、`TestTheStartHoldsTheAccountToReading`。
- **语句**（`adapters/direct/pgsql/statement.go`）：标识符只来自定义，先与数据库目录对照再加引号；关系必须在配置允许的 schema 里或是配置里的命名查询；每个值都是绑定参数；`search_path`、时区、时限由平台在事务里设定。测试：`TestNamesAreQuoted`、`TestNamedQueries`、`TestTheStatementMeansWhatThePlatformMeans`（每种数据库跑同一套 `adapters/direct/directtest`，其中 500 多个筛选与独立算出的期望比对）。
- **MySQL**（S31-D，`adapters/direct/mysql`）：账号按 `SHOW GRANTS` 逐条看，激活它的全部角色之后，除 `SELECT`、`SHOW VIEW`、`SHOW DATABASES` 之外的任何权限都拒绝，包括 `EXECUTE`、转授权与将来新增的权限名。每次读取重设会话（引号规则、反斜杠、时区、只读、时限），不依赖服务器或连接池留下的设置；文字按 UTF-8 字节比较，不按排序规则，所以“a”与“A”是两家公司。数据库用警告代替出错的地方（文字当作 0、`GROUP_CONCAT` 截断）整次失败。驱动不许读本地文件、不许明文发送密码、不许多条语句，它自己的日志关闭。测试：`TestMySQLAnAccountThatCanWriteIsRefused`、`TestGrants`、`TestMySQLNamesAreQuoted`、`TestMySQLTextsAreComparedAsTheyAre`、`TestMySQLWhatTheDatabaseMakesUpIsNotShown`、`TestMySQLThePasswordNeedsTLS`、`TestTheShippedServerReadsMySQLItself`。
- **接口**（S31-E，`adapters/direct/api`、`adapters/direct/request.go`）：平台只发配置里写好的请求，查询只往运维指定的参数里填日期和公司，永远不进路径或参数名。密钥只在运维指定的一个请求头里，只发往 `base_url`：必须 https 且校验名字（明文只允许回环 IP），不跟随重定向，不用环境里的代理，路径不能跳出 `base_url`。接口收窄过的行由平台再按名单、日期、筛选收窄一遍，所以接口忽略参数也不会多给一行；应答不能证明完整就拒绝。应答至多读 8 MiB（解压后）。拒绝与日志只有代码和列，没有应答内容、地址或密钥。测试：`TestAnAPIMeansWhatThePlatformMeans`、`TestWhatAnAPIIsAsked`、`TestTheKeyGoesToTheAPIAndNowhereElse`、`TestTheKeyNeedsTLS`、`TestAnAnswerIsAllThatWasDeclaredOrNothing`、`TestTheOptionsOfAnAPI`、`TestTheShippedServerAsksAnAPIItself`。**与数据库不同**：接口没有办法回答“这个密钥能做什么”，平台无法像拒绝可写账号那样拒绝它。审查时看：密钥在业务系统里是否真的只读；POST 的请求是否真的只查询；写了 `always` 的请求，接口是否真的从不截断。
- **谁看哪些行**（`adapters/direct/rights.go`、`source.go`、`identity/accessjwt/verifier.go` 的 `Companies`）：名单在绑定文件里，由运维维护并重载；一个人有几条绑定时取交集；直连产品没有名单、或别的产品有名单，整份文件拒绝。语句按范围列收窄；读回后平台再逐行核对范围值与每个筛选，不符即整次失败。授权在每次披露时按此刻的绑定与此刻发布的数据集重新判断，读取凭证绑定内容摘要，改过任何一处都不认。测试：`TestCompaniesAndEverything`、`TestAuthorityIsAskedNow`、`TestWhatComesBackIsChecked`、`TestCompaniesAreWhatEveryBindingAllows`、`TestTheShippedServerReadsADatabaseItself`，以及对着直连源跑来源协议的检查器（`directtest` 的 “the checker of the source protocol”）。
- **存了什么**：读出的行在平台库里至多 15 分钟（`direct_reads`，行级安全，表自己限制时长），到期由服务器清空、由清理任务删除。测试：`runDirectReadContract`（内存、PostgreSQL、以应用角色在行级安全下）、`TestTheServerEmptiesExpiredReads`。
- **凭据**：密码只从环境变量读；必须 TLS 且校验名字，没有跳过校验的选项，明文只允许回环 IP。测试：`TestThePasswordNeedsTLS`、`TestTheOptions`。
- **负载**：每条语句的时限、同时语句数、1000 行与 1 MiB 的上限；声明了 `max_rows` 的数据集至多 100,000 行、2,000,000 个单元格、64 MiB，每个连接同时两次这样的读取（S29-C）。每台服务器各算各的。
- **大结果**（S29，ADR 0033，`reporting/parts.go`、`storage/postgres/parts.go`、迁移 021）：超过一千行的结果分块存在 `asset_parts`，同样按人做行级安全，同样到期；未发布的块至多 15 分钟。快照的摘要覆盖每一块的摘要，页面与文件逐块核对后才发出，发送途中发现不符就断开连接，不会成为一个完整的下载。单据、出具与明细的 PDF 对大结果一律拒绝，不会当成空的。每人能占多少由 `stored_rows` 限定。一次披露的数据比以前多得多（整张导出至多 100 万行），授权仍是同一套，在开始发送前核对一次。测试：`runPartContract`（内存、PostgreSQL、以应用角色在行级安全下）、`TestALargeResultIsExportedThroughALayoutAndThroughItsReport`。审查时看：`stored_rows` 与数据库容量是否相称；下载日志是否足以回答“谁在什么时候取走了整张表”。
- **审查时看**：绑定文件的 `companies` 由谁维护、人员调岗后多久更新——这是直连与协议最大的差别，平台不会知道业务系统里的变动；数据集的范围列是否真的是“这一行属于谁”；命名查询的文字（它以只读账号执行，平台不解析它）；账号是否指向副本。
- **谁定义数据集**（S31-B，`transport/httpapi/datasets.go`、`storage/postgres/datasets.go`）：`/data-sources` 下每条路由（含读取）都要求 `modeler` 角色，默认没有任何绑定带它；发布必须是保存者之外的第二个 modeler，并且先记审计；来源的表名、列名、注释只给 modeler，读者的目录里没有。定义数据不等于能看数据：预览按 modeler 自己名单里的公司读，至多 50 行，不保存。撤回对已经做出的结果同样立即生效。定义在库里带摘要，被人改过就整个产品停读。测试：`TestADatasetIsMadePublishedReadAndWithdrawn`、`TestWhoMayWorkOnDatasetsAndOnWhich`、`TestAPreviewShowsRowsOrWhatStoppedThem`、`runDatasetContract`（内存、PostgreSQL、以应用角色在行级安全下）、`TestTheShippedServerServesTheDatasetsItsModelersPublish`。审查时看：两个 modeler 是否真的互相看过范围列选得对不对，这是平台判断不了的。
- **人工维护的数据表**（S31-F，`adapters/direct/files.go`、`adapters/direct/files`、`transport/httpapi/files.go`、`storage/postgres/files.go`）：这里平台自己保存业务数据，不过期，所以多了三件事。**谁能看到整张表**：上传、查看行、比较、确认、清空、删除都要 `modeler` 且名单是 `*`；其他建模者只看到有哪些表和列，读者按名单只看到自己的行。**一个人不能让自己的数字生效**：确认者必须不是保存者，平台按保存者的摘要核对，配置里没有关掉它的选项；确认与停用先记审计再执行。**存下的不能改**：一版的行带摘要，数据库的策略只许把行清空，不许改写；手工改过的一版读取时拒绝。粘贴的文字在服务端解析：正文至多 1 MiB，耗时只随长度增长（`TestTheLargestTextIsReadInItsLength`），只有制表符与逗号两种分隔，没有公式求值，没有压缩包；拒绝只带行、列与代码，不带值，日志也没有。测试：`runFileContract`（内存、PostgreSQL、以应用角色在行级安全下）、`TestWhatIsNotExactIsRefused`、`TestAVersionThatWouldStopAReportIsFound`、`TestWhoKeepsTheFiles`、`TestATableIsGivenConfirmedReadAndReplaced`、`TestWhoMayWorkOnFilesAndOnWhich`、`TestTheRolesAndTheAuditOfFiles`、`TestTheShippedServerKeepsTheTablesPeopleGiveIt`。审查时看：名单为 `*` 的建模者是哪几位，两人是否真的互相核对过合计；表里有没有个人信息，用完是否清空；有没有人用它重抄某个系统已有的数据。
- **已知不覆盖**：视图或命名查询调用的函数若以别的身份执行（`SECURITY DEFINER`、`dblink`），平台的只读事务管不到它在别处的写入；只有一个范围列，没有列级或行级的其他规则；数据库管理员能看到平台的语句与参数（含筛选值）；数据是否真实、口径是否正确仍要对账（上线清单第 18 项）。

## 标签与 PHI（L2、L3、L4，ADR 0035、ADR 0038，docs/L2_SCOPE.md 至 docs/L4_SCOPE.md）

标签在这里设计和保存，由打印产品 PHI 打印：每次打印把标签和这一次的值一起交给 PHI。要审查的是：送出去的是什么、送到哪里、谁能让一张标签变得可以打印、谁能打印，以及页面说的打印结果是不是真的。

- **要成立的**：预览和发布只送模板、参数规则和示例值；打印才送这一次的值，值不存、不进日志、不进审计；只送到运维写的地址，只打到运维写的站点；没有 `publisher` 角色的人不能发布或撤回；没有发布的版本只有设计者和发布者能试打一张；撤回以后谁也打不出那个版本。
- **去哪里**（`labels/phi/phi.go`）：地址、密钥的变量名、租户的对应都只在配置里，没有接口能改。必须 https 且校验名字，明文只允许回环 IP；不跟随重定向（密钥在请求头里），不用环境里的代理；每种应答都有字节上限，每次请求有时限。变量名写成本服务器另一个密钥的名字时拒绝启动，免得把它送给 PHI。测试：`TestTheKeyStaysAtTheAddress`、`TestNoProxyOfTheEnvironment`、`TestTheConfiguration`、`TestWhatAnAnswerMeans`。
- **一个租户到不了另一个**：PHI 的租户和站点由登录者的租户查配置得到，请求里没有它们；别的站点的打印机不列出，写了它的名字也被拒绝；标签在行级安全下只属于自己的租户。测试：`TestPostgresLabelContract`（以应用角色在行级安全下再跑一遍）、`transport/httpapi/labels_test.go`。
- **一个人可以既保存又发布**（ADR 0035 第 2 问，产品负责人的决定）：标签不受 ADR 0018 第二个人的限制，谁保存、谁发布都进审计。要把两件事分给两个人，只能靠分别给 `designer` 与 `publisher`。
- **谁能打印**（ADR 0038 第 1 问）：租户里能登录的人都能打印已发布的标签；每次打印先核对值再交出去，记审计 `label.print`，对象是 PHI 的任务编号。一次至多 500 张。测试：`transport/httpapi/label_prints_test.go`、`integration/label_prints_test.go`。
- **不会多打**：交给 PHI 的键由标签、人和客户端的 `Idempotency-Key` 算出，同一个请求再送一次只打一次，两个人的键不会相同；没有应答时说明不知道，不自己换键重打。平台不排队，不会在人走开以后忽然打出来。
- **结果是 PHI 说的**：“已送到打印机”不写成“已打印”，PHI 不能确定的写“需要核对”。打印的列表给能看这张标签的人看，没有值，也没有是谁打的。
- **PHI 的原话**：拒绝的原因要给设计者看，因为它指出是哪个元素。去掉控制字符与看不见的方向字符，至多 500 字，页面只作文字显示；不进日志、不进指标。预览图带自己的 `Content-Security-Policy`，页面以数据地址显示它，没有新的来源。测试：`TestPHIsWordsArePlain`、`console/labels.dom.test.mjs`。
- **日志**里没有标签的名称、内容、值，也没有 PHI 的地址、密钥和原话（`server/labels_test.go`）。
- **标签上的图片**（L3，`labels/image.go`、`transport/httpapi/label_images.go`、迁移 026）：人上传的文件，只收 PNG 与 JPEG，至多 512 KiB、每边 2000 像素；先核对尺寸再解码，解码后重新写出，文件里附带的其他内容不留（与文档模板的图片同一个 `doctemplates.NormalizeImage`）。同一张只存一份，每个租户至多 200 张，在行级安全下只属于自己的租户；`designer` 才能上传和删除。有标签的某个版本用着时不能删除，保存标签与删除图片在各自的事务里互相看得到，不会留下指向空处的标签。发给 PHI 的是图片本身，不是地址。取图片时带自己的 `Content-Security-Policy` 与 `nosniff`，页面以数据地址显示。测试：`integration/label_images_test.go`、`transport/httpapi/labels_test.go`（`TestTheImagesOfLabels`）。
- **审查时看**：PHI 的密钥在 PHI 那边能进哪些租户、哪些站点；PHI 不知道是谁打印的，它的记录里都是 `idp-reporting`，要按任务编号到这里的审计里找人；PHI 把值和任务一起保留多久；标签上的示例值是人写的，不要写真实客户的数据。
- **已知不覆盖**：纸上印得对不对，这个平台和大多数打印机都不知道；能不能扫，要用扫码枪试。值对不对，只核对了类型、长度和必填，不核对它是不是那个箱子的。

## 填写式模板（ADR 0041，docs/FILL_SCOPE.md）

人把内容直接填进模板，平台把填的内容保存下来，做成 PDF。要审查的是：填的内容谁看得到、留在哪里，以及印出来的东西会不会被当成正式单据。

- **要成立的**：一份记录只有填写人自己能列出、打开、修改、出 PDF 和删除，任何角色都不例外；填的内容不进日志、不进审计、不进拒绝信息；印出来的每一页都写着“人工填写，未经系统核对”，模板不能去掉它，也不能显示正式编号；没有发布的模板不能填。
- **做法**：`fills` 表按身份行级安全，与定时报表同一套策略；别人的记录和不存在的一样是 404。保留主体 `~team` 不能有记录。拒绝信息只有第几份、第几行、哪个字段和原因代码。审计 `fill.output` 的对象是记录的编号。
- **不能冒充数据**：`~fill` 不是任何产品，配置里写这个名字拒绝启动；它没有快照，所以查询、报表、正式出具都拿不到它。页脚的那一行在版面以外，由渲染器自己写（`export/pdf/fill.go`）。
- **输入当作数据**：值只作为数据交给 Typst，不作为标记；页面只用文字节点显示。从 Excel 粘贴在浏览器里解析，至多 256 KiB 一份记录；复制列名时，会被表格当成公式的内容前面加一个撇号。
- **图片**：共享到公司的模板，它的图片和底稿复制到公司的共享存储，**租户里能登录的人都看得到**。只能带走本人的和本公司的；取不到的拒绝，不说明在哪里。能登录的人都能列出共享的图片和用到它们的团队模板；只有 `publisher` 能删，审计记为 `design.change`。已发布或最新的版本在用时拒绝；删除与保存、发布模板用同一把锁，不会留下指向空处的新版本。
- **重复的保存**：记录的编号由人和请求带来的钥匙算出，换一个人用同一把钥匙得到的是自己的记录；钥匙对上而内容不同时只答 409，不透露原来的内容。钥匙不进日志。
- **代码**：`doctemplates/fill.go`、`doctemplates/carry.go`、`doctemplates/shared.go`、`fills/fills.go`、`transport/httpapi/fills.go`、`transport/httpapi/shared_assets.go`、`storage/postgres/fills.go`、迁移 029。测试：`transport/httpapi/fills_test.go`、`integration/fills_test.go`、行级安全测试、`integration/erase_test.go`、`console/fills.dom.test.mjs`。
- **审查时看**：人可以在这里填任何内容，包括个人信息，平台不知道填的是什么，本人不删就一直在。有人离开公司时，用 `reporting-migrate erase` 清除（docs/OPERATIONS.md）；数据库备份里还有，到备份自己的期限为止。
- **已知不覆盖**：填的内容是否真实；下载以后的文件；预览会占用渲染器，靠 `max_in_flight` 和渲染的并发上限，没有按人限速。

## 已知没有覆盖的

- 真实发行方、各产品对来源协议的实现与自检、数据对账与准入决定（上线清单第 16–19 项）。
- 令牌吊销与 JWKS 自动发现；时钟偏差容忍为零。
- 浏览器登录只对假的身份提供方测过；没有发现文档、提供方登出、静默续期与刷新令牌；`private_key_jwt`、mTLS 客户端认证与不透明访问令牌不支持；防重放记录只在单个进程内（跨服务器依赖提供方的一次性规则）；未认证的兑换路由没有按来源限速，靠 `max_in_flight`、16 个并发槽与负载均衡器（ADR 0019，docs/S15A_SCOPE.md）。
- 追踪只到日志：请求按 W3C Trace Context 带 `trace_id`/`span_id`（S14-A），但没有 span 导出器；后台任务的追踪不是受理它的请求的追踪（存储里没有这个字段）。TLS 证书自动续期；systemd 单元示例未经测试（上线清单第 13–15 项）。
- 容量数字是一台机器上的合成测量，不是生产规划（docs/CAPACITY.md）。
- 演示只有一个可登录的身份；跨身份隔离只在 Go 测试里验证（docs/TEST_SCENARIOS.md）。
- 仓库里没有渗透测试或第三方安全审查的记录。

## 怎么跑这些测试

```bash
go test ./...                                    # 没有数据库、对象存储或 Typst 的测试会明确 SKIP
REPORTING_S01_REQUIRE_PG=1 go test -p 1 ./...    # 再设置两个测试库的 DSN（README“构建与运行”），行级安全、出具与围栏才会运行
npm run lint
node --test console/dom.test.mjs console/embed.dom.test.mjs
```

对象存储与 Typst 的测试另需 `REPORTING_OBJECT_STORE_TEST_*` 与 `REPORTING_TYPST*` 环境，写法照 `.github/workflows/ci.yml`。
