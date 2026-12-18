// Isolated synthetic upstream and slow-client probe for deployment validation.
package main

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

var finished atomic.Bool

func main() {
	if len(os.Args) > 1 {
		probe()
		return
	}
	http.HandleFunc("/r50/location", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://example.invalid/"+strings.Repeat("a", 8192-len("https://example.invalid/")))
		w.WriteHeader(302)
	})
	http.HandleFunc("/r50/post", func(w http.ResponseWriter, r *http.Request) {
		n, e := io.Copy(io.Discard, r.Body)
		if e != nil {
			http.Error(w, "read", 500)
			return
		}
		fmt.Fprint(w, n)
	})
	http.HandleFunc("/r50/slow", func(w http.ResponseWriter, r *http.Request) {
		finished.Store(false)
		w.Write([]byte(strings.Repeat("x", 2<<20)))
		finished.Store(true)
	})
	http.HandleFunc("/r50/progress", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, finished.Load()) })
	if e := http.ListenAndServe("127.0.0.1:18080", nil); e != nil {
		panic(e)
	}
}
func probe() {
	port := os.Args[1]
	host := os.Args[2]
	tcp, e := net.Dial("tcp", "127.0.0.1:"+port)
	if e != nil {
		panic(e)
	}
	defer tcp.Close()
	tcp.(*net.TCPConn).SetReadBuffer(1024)
	c := tls.Client(tcp, &tls.Config{InsecureSkipVerify: true})
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "GET /r50/slow HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host)
	resp, e := http.ReadResponse(bufio.NewReader(c), nil)
	if e != nil || resp.StatusCode != 200 {
		panic(fmt.Sprint("slow response ", e))
	}
	defer resp.Body.Close()
	client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	defer client.CloseIdleConnections()
	start := time.Now()
	for time.Since(start) < time.Second {
		r, e := client.Get("http://127.0.0.1:18080/r50/progress")
		if e == nil {
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if string(b) == "true" {
				fmt.Println("backend released within", time.Since(start))
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	panic("slow reader retained backend for 1s")
}
