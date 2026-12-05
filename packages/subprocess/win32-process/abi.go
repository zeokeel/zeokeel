// Port of DSH packages/subprocess/win32-process/src/abi.ts.
//
// Generic Win32 process, stdio, and Job Object constants verified on x64.

package win32process

// Win32 constants (values verbatim from DSH abi.ts).
const (
	STARTF_USESTDHANDLES                               = 0x00000100
	STARTF_USESHOWWINDOW                               = 0x00000001
	SW_HIDE                                            = 0
	HANDLE_FLAG_INHERIT                                = 0x1
	INFINITE                                           = 0xFFFFFFFF
	WAIT_TIMEOUT                                       = 258
	CREATE_SUSPENDED                                   = 0x4
	CREATE_UNICODE_ENVIRONMENT                         = 0x400
	ERROR_INSUFFICIENT_BUFFER                          = 122
	ERROR_BROKEN_PIPE                                  = 109
	ERROR_NO_DATA                                      = 232
	JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE                 = 0x00002000
	JobObjectBasicAccountingInformation                = 1
	JobObjectExtendedLimitInformation                  = 9
	JOBOBJECT_BASIC_ACCOUNTING_SIZE                    = 48
	JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET = 40
	JOBOBJECT_EXTENDED_LIMIT_SIZE                      = 144
	JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET              = 16
	STARTUPINFOW_SIZE                                  = 104
	PROCESS_INFORMATION_SIZE                           = 24
)
