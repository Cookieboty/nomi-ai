//go:build !race

package procbox

// raceJobMemorySlack：非 race 构建没有 TSan 影子内存，作业内存上限保持原样（正式构建走这里）。
const raceJobMemorySlack uintptr = 0
