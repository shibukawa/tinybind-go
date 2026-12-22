# httpbind フレームワーク実装者向けガイド

このガイドは、tinybind の**上に**ウェブフレームワークを作る人のためのものである。
扱うのはルーティング —— ルートがどうやって登録済みハンドラになるか、それぞれの
やり方で生成が何を見られるか、どこから先が実装者の責務か。

言語仕様と通常のアプリケーション利用は [httpbind.ja.md](httpbind.ja.md) を先に
読むこと。探索型ルータには専用のガイド
[httpbind_discovered_router.ja.md](httpbind_discovered_router.ja.md) があり、
ページの形、セグメント記法、レイアウト、サーバーアクション、生成される出力を
そこで扱う。描画側 —— 境界プロトコル、クライアントランタイム、head のマージ ——
は [htmlbind_frameworkowner.ja.md](htmlbind_frameworkowner.ja.md) にある。
ここではどれも繰り返さない。

## 2つのルータ —— 汎用と特化

tinybind にはハンドラを `ServeMux` に載せる方法が2つある。同じ機能の2つのスタイル
ではないし、API とページの住み分けでもない。

**登録型ルータ**は昔ながらの標準的な Go のやり方であり、天井が無い。登録は実装者
が書き、ハンドラは好きなものを書き出す —— JSON でも HTML でもファイルでもストリーム
でも。生成は登録を読んで、そのハンドラが何をバインドし何を返すかを知る。

```go
mux.HandleFunc("POST /users/{id}", updateUser)
```

API 専用の性質は何ひとつ無い。API は単に、生成される OpenAPI が元を取るケースと
いうだけだ。登録型ルートから HTML を返すのはごく普通のことで、きちんとサポート
されている。長いあいだ、このリポジトリではそれが唯一のやり方でもあった。

**探索型ルータ**は、その汎用性を1つの形と引き換えにする。人が URL を辿ると、
テンプレートとそのレイアウトから描画されたページが返る。だからトラフィックは
`GET` になり、入力は URL が運ぶものだけになる。ディレクトリを作れば、生成が登録を
書く。

```
pages/users/id_/page.tb.html    → GET /users/{id}
```

その形の内側にいるかぎり、歩いて登録するループを書かなくてよい。外に出れば
登録型に戻る。これは代替手段というより、すべてが立っている土台である。

この適用範囲の違いが、それぞれが流れる向きを決める。汎用ルータは Go のコードに
よって定義されるので、Go のソースが真実で生成はそれを読む。ページのルータは
ページによって定義されるので、ファイルシステムが真実で生成が Go を書く。

| | 登録型ルータ | 探索型ルータ |
| --- | --- | --- |
| 適用範囲 | `net/http` が返せるものすべて | テンプレートから描画される `GET` ページと、そのサーバーアクション |
| メソッド | 任意 | ページは `GET`、アクションは `POST` |
| レスポンス | ハンドラが書いたもの | 描画されたページ（ハンドラの段を取らないかぎり） |
| ハンドラの入力源 | パス、クエリ、ヘッダ、Cookie、ボディ、multipart | ページはパスとクエリ、アクションは任意 |
| ルートを定義するもの | Go ソース中の登録呼び出し | `page.tb.html` を持つディレクトリ |
| ハンドラを書く人 | 常に実装者 | ページは生成、アクションは実装者 |
| 生成されるもの | リクエスト/レスポンスのバインディング、OpenAPI | コンポーネント、デコーダ、`ServeMux` |
| `mux.HandleFunc` を呼ぶ人 | 実装者 | 生成された `Register` |
| OpenAPI | 出る | 設計として出ない |
| 1回の実行の単位 | 1パッケージディレクトリ | 1ルートツリー |
| 設定の接合部 | `Options` の呼び出しパターン | `Emitter` のテンプレートとシンボル |
| 生成が失敗する条件 | パターンがコンパイル時定数でない | ディレクトリ名が正当な import パス要素でない |

この表の2行は同じ事実を2度見ているにすぎない。`GET` にボディは無いので、パスと
クエリが**ページ**の持ちうる入力面のすべてになる。ページが `Bind` のタグ語彙を
まったく必要とせず、入力が構造体ではなく普通の Go の引数である理由もそこにある。
サーバーアクションはその形のもう半分だ。ボディを読み、そして実装者が書く普通の
ハンドラである。変更操作が返さなければならないものを、固定の型付き戻り値では
覆えないからにほかならない。

実務上の差はむしろ最後の行である。登録型は評価できない式に敗け、探索型は Go が
受け付けないディレクトリ名に敗ける。どちらの失敗も黙って起きることはない。

2つのルータは交渉せずに1つの mux を共有する。

```go
mux := http.NewServeMux()
mux.HandleFunc("POST /api/users/{id}", updateUser)   // 登録型: 自分の JSON API
pages.Register(mux)                                   // 探索型: ページとアクション
```

`Register` は mux を自分で作ると主張せず既にあるものを受け取る。そこから先は
素の `ServeMux` の挙動である。登録順は関係ない。生成された `/{$}`
のルートは手で登録した `/api/` のサブツリーに手を出さず、未マッチのパスは 404 の
まま、`GET` しか無いページへの `POST` は 405 のままである。

衝突が1つだけ現実にある。同じメソッドとパスを2回登録すると panic する。
`ServeMux` が重複パターンに対してそうするからだ。手書きのルートが生成されたルート
を覆うと、黙って上書きされるのではなく起動時にクラッシュする —— 望ましい失敗方だが、
同時に、そのパターンを既に手で登録しているサーバーにページを1つ足すと壊れうる、
ということでもある。

ページが登録するのは通常 `GET` だけなので、そのパスの `POST` は好きに使える。例外は
テンプレートが `<form server-action="…">` を宣言しているページだ。`action` を持たない
form はページ自身の URL に送信されるので、そのページは自分のパスに `POST` も登録し、
hidden フィールドで振り分ける。そのアドレスの `POST` を既に手で処理していたなら、form
を足した時点で上のクラッシュになる。裸のボタンに付いた `server-action` はここに影響しない。
ボタンにはネイティブな送信経路が無く、`POST` を登録しないからだ。

## 登録型ルータ

生成はルート登録を読んで3つのことを知る。パターン、ハンドラ、そしてそのハンドラが
バインドし書き出す型。そこからバインディングコードと OpenAPI ドキュメントを作る。
登録そのものは決して生成しない。

### 自分の API を教える

フレームワークが `http.ServeMux` と `httpbind.Bind` をそのまま露出することは
まれである。呼び出しレジストリは、探索が実装者のラッパーに一致するために存在する。

```go
calls := generator.NewCallRegistry()
if err := calls.Register(generator.RequestBindCall(
	generator.Function("example.com/framework", "Parse"),
	generator.GenericType("request", 0),
)); err != nil {
	return err
}
options, err := calls.Options(generator.DefaultOptions())
```

`Options` はルート側も持つ。`ServeMuxes` は `Handle` と `HandleFunc` を登録と
みなす型を、`RouteMethods` は別名のメソッドを持つ mux を、`RouteFunctions` は
パッケージレベルの登録関数を指定する。いずれも権威的な集合であり、設定すると
組み込みの識別子は**拡張ではなく置換**される。標準のものも欲しいときに
`DefaultOptions` を土台にするのはそのためだ。

同一性は名前ではなく `go/types` で解決される。設定していない型の `HandleFunc`
という名前のメソッドは登録ではない。無関係な API がルーティングと誤認されない
のはこの性質による。

### 型が型引数ではなく引数にある場合

`GenericType` はロールを型引数から読む。ラッパーによっては、型がそこにない。
キャッシュの参照が最も分かりやすい例だ。キャッシュする*結果*についてジェネリック
であり、生成コードを必要とするのはその隣にあるキーのほうである。

```go
// func Memo[T any](ctx context.Context, key cachekeybind.CacheKey, fetch func(context.Context) (T, error)) (T, error)
calls.Register(generator.CacheKeyCall(
	generator.Function("example.com/framework", "Memo"),
	generator.ArgumentType("key", 1),
))
```

`ArgumentType` は 0 始まりの*値*引数のインデックスを取り、そこに渡される値の
静的な型を読む。生成されるメソッドはその型に付くので、generator はその型を宣言
しているパッケージで動かす必要がある。別パッケージのキー型は生成されずに報告
される。item と entity の codec と同じ規則である。

印を付けた構造体がどう見えるか、生成されるキーが何を含むかは
[cachekeybind 利用ガイド](cachekeybind.ja.md)を参照。

### 型を名指すコールサイトが無い場合

操作を自分で見つけるフレームワーク —— たとえばディレクトリツリーから —— では、
関数の引数型や結果型を `Parse[T]` や `WriteAPI[T]` で名指す箇所がどこにもない。
ディスカバリには読むものがないので、リクエストの側で型を名指す:

```go
artifacts, err := generator.New(options).GenerateArtifacts(ctx, generator.GenerateRequest{
	Dir:      directory,
	Packages: set,
	Types: []generator.TypeRequest{
		{Name: "RetireInput", Want: generator.WantDecodeObject | generator.WantSchema | generator.WantFormBind},
		{Name: "UserDetail", Want: generator.WantEncode | generator.WantSchema},
	},
})
```

名前は、生成対象のパッケージで宣言された修飾なしの struct 型。各ビットが生むもの:

| Want | 生成物 | 出力先 |
| --- | --- | --- |
| `WantEncode` | `jsonbind.RegisterEncode` / `RegisterAppend` | binding アーティファクト |
| `WantDecode` | `jsonbind.RegisterDecode` | binding アーティファクト |
| `WantFormBind` | `httpbind.RegisterBind`（`Bind[T]` とページの `server-action` が動く） | binding アーティファクト |
| `WantDecodeObject` | `func BindObject<Type>(data []byte) (<Type>, error)` | binding アーティファクト |
| `WantSchema` | `const <Type>Schema = "…"`（JSON Schema 2020-12 文書） | `ArtifactTypeSchema` |

コーデックとバインダのビットはコールサイトと同じ usage に入る。だから両方の経路で
届く型も生成は一度きりで、型を宣言したファイルの binding アーティファクトに入り、
入れ子の struct は必要なコーデックを得るが自身は登録されない。名前は
`ObjectBindFuncName` と `SchemaConstName` が綴るので、生成されるレジストリは
アーティファクトより先にそれを呼べる。

`BindObject<Type>` は、その型のリクエストバインダの JSON 側を、呼び出し側が
すでにパースしたオブジェクト（JSON-RPC の `params.arguments` など）に対して
走らせるもの。input / payload 名で読み、`default` を適用し、`check` を走らせ、
同じ JSON ボディに対して `httpbind.Bind[T]` が返すのと同じ値で失敗する。つまり
失敗したフィールドを `Fields` に並べた 400 の validation `*HTTPError`、または
400 のパースエラー。空の文書は `{}` として扱うので、`required` はちゃんと報告される。
path / query / header / cookie / method / file のフィールドを持つ型は拒否する。
JSON オブジェクトはそのどれも運ばず、そこへの check は毎回失敗するから。
適用している変換は `httpbind.MapBindError`。fasthttp ランタイムにも同じ関数があり、
fasthttp 側のバインダにも同じ `BindObject<Type>` が入る。

スキーマは OpenAPI コンポーネントの規則に従う —— `check` は `minimum`・
`maxLength`・`format`・`required` に、`enum` と `default` はそのまま、doc コメントは
型と各フィールドの `description` になる —— うえで、単独の文書に直される。
入れ子の struct は `$defs` へ移り、自分自身を持つ型は `#` を参照し、ポインタは
`nullable` ではなく `null` の選択肢に、バイト列は `format: byte` ではなく
`contentEncoding: base64` になる。型は運ばれ方で記述される。`WantDecodeObject` か
`WantFormBind` を求められた型はバインダが読む名前で、それ以外はエンコーダが書く
文書で。両方向で求められた型も定数は一つなので、二つの読み方が食い違う場合
（json タグが input フィールドの名前を変えている、など）は、どちらかを黙って
採らずにリクエストを拒否する。

`Types` を読むのは `GenerateArtifacts` と `GenerateArtifactsWithRoutes`。
`GeneratePackage` は固定の出力ファイルを書くだけでスキーマの行き先が無いので、
これを拒否する。`Options.TypeRequests` は同じリストを常設オプションとして持つもので、
生成フィンガープリントに含まれる。

### 見えないもの

探索は静的でパッケージ内に閉じており、推測せずにその旨を報告する。

```go
mux.HandleFunc("GET " + prefix, handler)   // コンパイル時定数でない
for _, r := range routes {                  // 反復ごとのパターンが不明
	mux.HandleFunc(r.Pattern, r.Handler)
}
otherPackage.RegisterRoutes(mux)            // ハンドラの葉が別パッケージ
```

いずれもファイル・行・理由を名指しする診断を出し、該当ルートは誤った内容で
文書化されるのではなく OpenAPI から省かれる。CI では `-check` を付けて、これらの
診断でビルドを落とすこと。

パッケージ内に閉じるという規則は、見た目以上にフレームワーク設計を規定する。
1回の実行がハンドラを別パッケージまで追わない以上、登録とその指すハンドラは
通常同居すべきである。2つのディレクトリは2つのプロセスであり、生成時に導出する
識別子が実行ごとのカウンタに依存してはならない、ということでもある。

## まだ無いもの

- 登録型は、動的・ループ・パッケージ外の登録を、すべて診断するのではなく依然
  として無視する。
- 探索型が登録するのは `GET` のページルートと `POST` のサーバーアクション
  エンドポイントである。その形の外にあるもの —— 別のメソッド、描画されたページ
  でないレスポンス —— は登録型ルートのままであり、それが本来の居場所である。
- `server-action` はルートツリーの中でしか使えない。テンプレート側はモードに
  依存しないので、欠けているのはフラットモードのテンプレートに対してハンドラを
  URL に解決する仕組みだけである。素直な実装は、上で述べた登録探索からパターンを
  読むことになる。

探索型ルータには専用の一覧が
[httpbind_discovered_router.ja.md](httpbind_discovered_router.ja.md) にある。
