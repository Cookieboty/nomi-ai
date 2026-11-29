//go:build race

package procbox

// raceJobMemorySlack：-race 构建下给 Job 内存上限留的余量。
// Windows 上 race 运行时（ThreadSanitizer）的影子内存也算进 Job 提交内存：解析 40MB 文件时
// 影子内存会让子进程超出 memMb+128MiB 的作业上限，TSan 分配失败后以它自己的默认退出码 66 退出，
// 抢在 worker 自己的 134 堆上限检测之前（TestParseInWorkerProcess 在 CI 上因此变红）。
// 正式构建没有 -race，影子内存为 0，正式包里这个常量不存在（见 race_off.go）。
const raceJobMemorySlack uintptr = 2 << 30 // 2 GiB
