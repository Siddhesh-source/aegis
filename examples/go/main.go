// An endpoint that Seki protects. docs/GUIDE.md leads here.
package main

import (
	"cmp"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
	"github.com/Siddhesh-source/seki/sdk/go/limit"
)

func main() {
	client, err := seki.New(seki.Options{
		Address:   cmp.Or(os.Getenv("SEKI_GRPC"), "127.0.0.1:8081"),
		Token:     cmp.Or(os.Getenv("SEKI_TOKEN"), "seki_example"),
		Plaintext: true, // only on your own machine
		Fallback:  seki.Local(3, time.Hour),
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	login := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "welcome") })
	protect := limit.HTTP{Client: client, Request: func(r *http.Request) (seki.Request, bool) {
		return seki.Request{Descriptors: map[string]string{"tenant": "large", "user": cmp.Or(r.FormValue("user"), "guest"), "endpoint": "login"}}, true
	}}
	http.Handle("/login", protect.Handler(login))
	server := &http.Server{Addr: "127.0.0.1:" + cmp.Or(os.Getenv("PORT"), "9000"), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
