// Package pdf reads PDF files with PDFium compiled to WebAssembly and run inside the
// process, so no native library and no cgo are involved and a malformed file can only
// corrupt the sandbox it runs in.
//
// The runtime is expensive to start (about three seconds), so it starts on the first PDF
// that is actually read and stays for the rest of the process. A program that never meets
// a PDF never pays for it. Builds made with the nopdf tag leave the code out and index
// everything else.
package pdf
