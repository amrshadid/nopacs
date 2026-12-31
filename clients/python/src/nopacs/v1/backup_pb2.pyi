import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import storage_pb2 as _storage_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class BackupRunState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    BACKUP_RUN_STATE_UNSPECIFIED: _ClassVar[BackupRunState]
    BACKUP_RUN_STATE_RUNNING: _ClassVar[BackupRunState]
    BACKUP_RUN_STATE_WHOLE: _ClassVar[BackupRunState]
    BACKUP_RUN_STATE_FAILED: _ClassVar[BackupRunState]
    BACKUP_RUN_STATE_INTERRUPTED: _ClassVar[BackupRunState]

class BackupTargetType(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    BACKUP_TARGET_TYPE_UNSPECIFIED: _ClassVar[BackupTargetType]
    BACKUP_TARGET_TYPE_DIRECTORY: _ClassVar[BackupTargetType]
    BACKUP_TARGET_TYPE_BUCKET: _ClassVar[BackupTargetType]
BACKUP_RUN_STATE_UNSPECIFIED: BackupRunState
BACKUP_RUN_STATE_RUNNING: BackupRunState
BACKUP_RUN_STATE_WHOLE: BackupRunState
BACKUP_RUN_STATE_FAILED: BackupRunState
BACKUP_RUN_STATE_INTERRUPTED: BackupRunState
BACKUP_TARGET_TYPE_UNSPECIFIED: BackupTargetType
BACKUP_TARGET_TYPE_DIRECTORY: BackupTargetType
BACKUP_TARGET_TYPE_BUCKET: BackupTargetType

class StorageOwner(_message.Message):
    __slots__ = ("storage", "generation")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    GENERATION_FIELD_NUMBER: _ClassVar[int]
    storage: str
    generation: int
    def __init__(self, storage: _Optional[str] = ..., generation: _Optional[int] = ...) -> None: ...

class BackupSection(_message.Message):
    __slots__ = ("tenant", "schema_version", "tables", "rows", "sha256", "snapshot_time", "event_history", "last_correction", "last_reception", "owners", "key_version")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    SCHEMA_VERSION_FIELD_NUMBER: _ClassVar[int]
    TABLES_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    SNAPSHOT_TIME_FIELD_NUMBER: _ClassVar[int]
    EVENT_HISTORY_FIELD_NUMBER: _ClassVar[int]
    LAST_CORRECTION_FIELD_NUMBER: _ClassVar[int]
    LAST_RECEPTION_FIELD_NUMBER: _ClassVar[int]
    OWNERS_FIELD_NUMBER: _ClassVar[int]
    KEY_VERSION_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    schema_version: int
    tables: int
    rows: int
    sha256: bytes
    snapshot_time: _timestamp_pb2.Timestamp
    event_history: str
    last_correction: str
    last_reception: str
    owners: _containers.RepeatedCompositeFieldContainer[StorageOwner]
    key_version: int
    def __init__(self, tenant: _Optional[str] = ..., schema_version: _Optional[int] = ..., tables: _Optional[int] = ..., rows: _Optional[int] = ..., sha256: _Optional[bytes] = ..., snapshot_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., event_history: _Optional[str] = ..., last_correction: _Optional[str] = ..., last_reception: _Optional[str] = ..., owners: _Optional[_Iterable[_Union[StorageOwner, _Mapping]]] = ..., key_version: _Optional[int] = ...) -> None: ...

class BackupSummary(_message.Message):
    __slots__ = ("format", "format_version", "installation_id", "time", "size_bytes", "sha256", "sections", "key_version")
    FORMAT_FIELD_NUMBER: _ClassVar[int]
    FORMAT_VERSION_FIELD_NUMBER: _ClassVar[int]
    INSTALLATION_ID_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    SECTIONS_FIELD_NUMBER: _ClassVar[int]
    KEY_VERSION_FIELD_NUMBER: _ClassVar[int]
    format: str
    format_version: int
    installation_id: str
    time: _timestamp_pb2.Timestamp
    size_bytes: int
    sha256: bytes
    sections: _containers.RepeatedCompositeFieldContainer[BackupSection]
    key_version: int
    def __init__(self, format: _Optional[str] = ..., format_version: _Optional[int] = ..., installation_id: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., size_bytes: _Optional[int] = ..., sha256: _Optional[bytes] = ..., sections: _Optional[_Iterable[_Union[BackupSection, _Mapping]]] = ..., key_version: _Optional[int] = ...) -> None: ...

class CreateBackupRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CreateBackupResponse(_message.Message):
    __slots__ = ("data", "summary")
    DATA_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    data: bytes
    summary: BackupSummary
    def __init__(self, data: _Optional[bytes] = ..., summary: _Optional[_Union[BackupSummary, _Mapping]] = ...) -> None: ...

class ExportTenantRequest(_message.Message):
    __slots__ = ("tenant",)
    TENANT_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    def __init__(self, tenant: _Optional[str] = ...) -> None: ...

class TenantExportSummary(_message.Message):
    __slots__ = ("summary", "transfer_key")
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    TRANSFER_KEY_FIELD_NUMBER: _ClassVar[int]
    summary: BackupSummary
    transfer_key: bytes
    def __init__(self, summary: _Optional[_Union[BackupSummary, _Mapping]] = ..., transfer_key: _Optional[bytes] = ...) -> None: ...

class ExportTenantResponse(_message.Message):
    __slots__ = ("data", "summary")
    DATA_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    data: bytes
    summary: TenantExportSummary
    def __init__(self, data: _Optional[bytes] = ..., summary: _Optional[_Union[TenantExportSummary, _Mapping]] = ...) -> None: ...

class BackupRun(_message.Message):
    __slots__ = ("id", "state", "slot_time", "start_time", "end_time", "directory", "file", "size_bytes", "sha256", "reason", "removed_time", "missing", "target_type")
    ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    SLOT_TIME_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    REMOVED_TIME_FIELD_NUMBER: _ClassVar[int]
    MISSING_FIELD_NUMBER: _ClassVar[int]
    TARGET_TYPE_FIELD_NUMBER: _ClassVar[int]
    id: str
    state: BackupRunState
    slot_time: _timestamp_pb2.Timestamp
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    directory: str
    file: str
    size_bytes: int
    sha256: bytes
    reason: str
    removed_time: _timestamp_pb2.Timestamp
    missing: bool
    target_type: BackupTargetType
    def __init__(self, id: _Optional[str] = ..., state: _Optional[_Union[BackupRunState, str]] = ..., slot_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., directory: _Optional[str] = ..., file: _Optional[str] = ..., size_bytes: _Optional[int] = ..., sha256: _Optional[bytes] = ..., reason: _Optional[str] = ..., removed_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., missing: _Optional[bool] = ..., target_type: _Optional[_Union[BackupTargetType, str]] = ...) -> None: ...

class ListBackupRunsRequest(_message.Message):
    __slots__ = ("state", "page_size", "page_token")
    STATE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    state: BackupRunState
    page_size: int
    page_token: str
    def __init__(self, state: _Optional[_Union[BackupRunState, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListBackupRunsResponse(_message.Message):
    __slots__ = ("runs", "next_page_token")
    RUNS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    runs: _containers.RepeatedCompositeFieldContainer[BackupRun]
    next_page_token: str
    def __init__(self, runs: _Optional[_Iterable[_Union[BackupRun, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class RunBackupRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class RunBackupResponse(_message.Message):
    __slots__ = ("run",)
    RUN_FIELD_NUMBER: _ClassVar[int]
    run: BackupRun
    def __init__(self, run: _Optional[_Union[BackupRun, _Mapping]] = ...) -> None: ...

class BackupBucket(_message.Message):
    __slots__ = ("endpoint", "region", "bucket", "prefix", "path_style", "access_key_id", "secret_access_key", "secret_access_key_set", "create_time", "update_time")
    ENDPOINT_FIELD_NUMBER: _ClassVar[int]
    REGION_FIELD_NUMBER: _ClassVar[int]
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    PREFIX_FIELD_NUMBER: _ClassVar[int]
    PATH_STYLE_FIELD_NUMBER: _ClassVar[int]
    ACCESS_KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SECRET_ACCESS_KEY_FIELD_NUMBER: _ClassVar[int]
    SECRET_ACCESS_KEY_SET_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    endpoint: str
    region: str
    bucket: str
    prefix: str
    path_style: bool
    access_key_id: str
    secret_access_key: str
    secret_access_key_set: bool
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    def __init__(self, endpoint: _Optional[str] = ..., region: _Optional[str] = ..., bucket: _Optional[str] = ..., prefix: _Optional[str] = ..., path_style: _Optional[bool] = ..., access_key_id: _Optional[str] = ..., secret_access_key: _Optional[str] = ..., secret_access_key_set: _Optional[bool] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class GetBackupBucketRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetBackupBucketResponse(_message.Message):
    __slots__ = ("bucket",)
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    bucket: BackupBucket
    def __init__(self, bucket: _Optional[_Union[BackupBucket, _Mapping]] = ...) -> None: ...

class SetBackupBucketRequest(_message.Message):
    __slots__ = ("bucket", "validate_only")
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    bucket: BackupBucket
    validate_only: bool
    def __init__(self, bucket: _Optional[_Union[BackupBucket, _Mapping]] = ..., validate_only: _Optional[bool] = ...) -> None: ...

class SetBackupBucketResponse(_message.Message):
    __slots__ = ("bucket", "test")
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    bucket: BackupBucket
    test: _storage_pb2.TestStorageResponse
    def __init__(self, bucket: _Optional[_Union[BackupBucket, _Mapping]] = ..., test: _Optional[_Union[_storage_pb2.TestStorageResponse, _Mapping]] = ...) -> None: ...

class DeleteBackupBucketRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class DeleteBackupBucketResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...
