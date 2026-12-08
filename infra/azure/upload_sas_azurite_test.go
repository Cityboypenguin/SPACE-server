package azurerepo

import (
	"bytes"
	"context"
	"crypto/tls"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
)

// アップロード用の署名付きURL（PresignedPutURL）が、Azure の Blob に対して
// 「期限内は何度でも書ける・期限を過ぎると断られる」ことを Azurite で確かめる。
//
// 緊急停止は URL の発行と受け入れを止めるだけで、発行済みの URL そのものは
// Azure が署名と期限だけで判定する（アプリには問い合わせない）。停止の後も PUT が
// 通るのは、この仕組みの上で当然に起きる。だから確かめるべきは「期限で切れること」。
//
// 普段は飛ばす。動かすときは HTTPS の Azurite を立て、そのアドレスを渡す
// （SAS は https だけを許すので、http の Azurite では確かめられない）:
//
//	AZURITE_BLOB_URL=https://127.0.0.1:10000/devstoreaccount1 go test ./infra/azure -run Azurite -v
//
// 署名に入るのはアカウント名・コンテナー・キーで、ホストは入らない。だから
// 本番の形（<account>.blob.core.windows.net）で作った URL のホストだけを Azurite へ
// 差し替えて送れる。本番はユーザー委任キーで署名するが、期限（se）の扱いは同じ。
func TestUploadSASExpiryAzurite(t *testing.T) {
	base := strings.TrimRight(os.Getenv("AZURITE_BLOB_URL"), "/")
	if base == "" {
		t.Skip("AZURITE_BLOB_URL が無いので飛ばす")
	}
	const (
		account = "devstoreaccount1"
		// Azurite の公開されている固定の鍵（本物の鍵ではない）。
		key       = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="
		container = "upload-sas-test"
	)
	insecure := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // 自己署名の証明書
	cred, err := azblob.NewSharedKeyCredential(account, key)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := azblob.NewClientWithSharedKeyCredential(base+"/", cred,
		&azblob.ClientOptions{ClientOptions: policy.ClientOptions{Transport: insecure}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := admin.CreateContainer(ctx, container, nil); err != nil && !strings.Contains(err.Error(), "ContainerAlreadyExists") {
		t.Fatal(err)
	}

	repo := &AzureBlobStorageRepository{sharedKeyCred: cred, accountName: account, containerName: container}
	toAzurite := func(u string) string {
		return strings.Replace(u, "https://"+account+".blob.core.windows.net", base, 1)
	}
	put := func(u string, body []byte) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPut, toAzurite(u), bytes.NewReader(body))
		for k, v := range repo.UploadRequestHeaders() {
			req.Header.Set(k, v)
		}
		res, err := insecure.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	size := func(name string) int64 {
		t.Helper()
		p, err := admin.ServiceClient().NewContainerClient(container).NewBlobClient(name).GetProperties(ctx, nil)
		if err != nil {
			return -1
		}
		return *p.ContentLength
	}

	// 期限内: 同じ URL で何度でも書ける（中身は差し替わる）。
	live := "staging/videos/1/live.mp4"
	u, err := repo.PresignedPutURL(ctx, live, "video/mp4", 15*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := put(u, []byte("first")); got != http.StatusCreated {
		t.Fatalf("期限内の1回目の PUT = %d, want 201", got)
	}
	if got := put(u, bytes.Repeat([]byte("x"), 1000)); got != http.StatusCreated {
		t.Fatalf("期限内の2回目の PUT = %d, want 201", got)
	}
	if got := size(live); got != 1000 {
		t.Fatalf("2回目で中身が差し替わっていない: %d バイト", got)
	}
	t.Log("期限内は同じ URL で2回書けた（2回目で中身が差し替わった）")

	// 期限切れ: 断られ、何も置かれない。
	expired := "staging/videos/1/expired.mp4"
	u, err = repo.PresignedPutURL(ctx, expired, "video/mp4", 3*time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second)
	if got := put(u, []byte("late")); got != http.StatusForbidden {
		t.Fatalf("期限切れの PUT = %d, want 403", got)
	}
	if got := size(expired); got != -1 {
		t.Fatalf("期限切れの PUT で %d バイト置かれた", got)
	}
	t.Log("期限を過ぎた URL の PUT は 403 で断られ、何も置かれなかった")
}
