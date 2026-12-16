package hls

func id3Text(data []byte) []byte {
	synchsafe := func(n int) []byte {
		return []byte{byte(n>>21) & 127, byte(n>>14) & 127, byte(n>>7) & 127, byte(n) & 127}
	}
	header := append([]byte{'I', 'D', '3', 4, 0, 0}, synchsafe(len(data)+11)...)
	header = append(header, 'T', 'E', 'X', 'T')
	header = append(header, synchsafe(len(data)+1)...)
	header = append(header, 0, 0, 3)
	return append(header, data...)
}
