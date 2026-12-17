/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Command microvm-guest serves the image lifecycle hooks and SSH WebSocket bridge.
package main

import (
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
)

func bridgeHandler(sshAddr string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ssh", func(w http.ResponseWriter, r *http.Request) {
		bridgeSSH(w, r, sshAddr)
	})
	return mux
}

func bridgeSSH(w http.ResponseWriter, r *http.Request, sshAddr string) {
	sshd, err := net.DialTimeout("tcp", sshAddr, time.Second)
	if err != nil {
		http.Error(w, "SSH is starting", http.StatusServiceUnavailable)
		return
	}
	defer sshd.Close()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"lambda-microvms"}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	stream := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	done := make(chan struct{})
	go copyToSSH(sshd, stream, done)
	io.Copy(stream, sshd)
	sshd.Close()
	ws.Close(websocket.StatusNormalClosure, "")
	<-done
}

func copyToSSH(sshd net.Conn, stream net.Conn, done chan<- struct{}) {
	io.Copy(sshd, stream)
	sshd.Close() // unblock the reader if the SSH client disconnected
	close(done)
}

func main() {
	bridgePort := strconv.Itoa(ports.Bridge)
	hooks := &guest{
		bridgeAddr: net.JoinHostPort("127.0.0.1", bridgePort),
		sshPort:    strconv.Itoa(ports.SSH),
		root:       "/",
	}
	bridge := &http.Server{
		Addr:              ":" + bridgePort,
		Handler:           bridgeHandler(net.JoinHostPort("127.0.0.1", hooks.sshPort)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { log.Fatal(bridge.ListenAndServe()) }()
	server := &http.Server{
		Addr:              ":" + strconv.Itoa(ports.Hooks),
		Handler:           hooks.handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
