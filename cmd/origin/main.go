package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
)

func main() {
	port := flag.String("port", "8000", "port to listen on")
	flag.Parse()

	// Health check endpoint
	http.HandleFunc("/health", func (w http.ResponseWriter, r *http.Request)  {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})

	// Default endpoint
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "hello from origin :%s, path=%s\n", *port, r.URL.Path)
	})

	log.Printf("origin listenting on :%s", *port)
	log.Fatal(http.ListenAndServe(":"+*port, nil))
}
