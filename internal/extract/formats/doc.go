// Package formats registers the document formats the indexer reads. The command imports it
// for its effect; the library packages do not, so a program that only queries an index
// does not link the readers.
package formats
