import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import field_mask_pb2 as _field_mask_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class StorageTier(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_TIER_UNSPECIFIED: _ClassVar[StorageTier]
    STORAGE_TIER_ONLINE: _ClassVar[StorageTier]
    STORAGE_TIER_ARCHIVE: _ClassVar[StorageTier]

class S3RecallTier(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    S3_RECALL_TIER_UNSPECIFIED: _ClassVar[S3RecallTier]
    S3_RECALL_TIER_STANDARD: _ClassVar[S3RecallTier]
    S3_RECALL_TIER_BULK: _ClassVar[S3RecallTier]
    S3_RECALL_TIER_EXPEDITED: _ClassVar[S3RecallTier]

class EncryptionAtRest(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ENCRYPTION_AT_REST_UNSPECIFIED: _ClassVar[EncryptionAtRest]
    ENCRYPTION_AT_REST_UNKNOWN: _ClassVar[EncryptionAtRest]
    ENCRYPTION_AT_REST_NONE: _ClassVar[EncryptionAtRest]
    ENCRYPTION_AT_REST_ENCRYPTED: _ClassVar[EncryptionAtRest]
    ENCRYPTION_AT_REST_DECLARED: _ClassVar[EncryptionAtRest]
    ENCRYPTION_AT_REST_NOT_DECLARED: _ClassVar[EncryptionAtRest]

class StorageTestStep(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_TEST_STEP_UNSPECIFIED: _ClassVar[StorageTestStep]
    STORAGE_TEST_STEP_WRITE: _ClassVar[StorageTestStep]
    STORAGE_TEST_STEP_READ: _ClassVar[StorageTestStep]
    STORAGE_TEST_STEP_COMPARE: _ClassVar[StorageTestStep]
    STORAGE_TEST_STEP_REMOVE: _ClassVar[StorageTestStep]

class StorageTestOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_TEST_OUTCOME_UNSPECIFIED: _ClassVar[StorageTestOutcome]
    STORAGE_TEST_OUTCOME_PASSED: _ClassVar[StorageTestOutcome]
    STORAGE_TEST_OUTCOME_FAILED: _ClassVar[StorageTestOutcome]
    STORAGE_TEST_OUTCOME_SKIPPED: _ClassVar[StorageTestOutcome]

class StorageFault(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_FAULT_UNSPECIFIED: _ClassVar[StorageFault]
    STORAGE_FAULT_UNREACHABLE: _ClassVar[StorageFault]
    STORAGE_FAULT_TLS_FAILED: _ClassVar[StorageFault]
    STORAGE_FAULT_REFUSED: _ClassVar[StorageFault]
    STORAGE_FAULT_NOT_FOUND: _ClassVar[StorageFault]
    STORAGE_FAULT_WRONG_ANSWER: _ClassVar[StorageFault]
    STORAGE_FAULT_ADDRESS_NOT_ALLOWED: _ClassVar[StorageFault]
STORAGE_TIER_UNSPECIFIED: StorageTier
STORAGE_TIER_ONLINE: StorageTier
STORAGE_TIER_ARCHIVE: StorageTier
S3_RECALL_TIER_UNSPECIFIED: S3RecallTier
S3_RECALL_TIER_STANDARD: S3RecallTier
S3_RECALL_TIER_BULK: S3RecallTier
S3_RECALL_TIER_EXPEDITED: S3RecallTier
ENCRYPTION_AT_REST_UNSPECIFIED: EncryptionAtRest
ENCRYPTION_AT_REST_UNKNOWN: EncryptionAtRest
ENCRYPTION_AT_REST_NONE: EncryptionAtRest
ENCRYPTION_AT_REST_ENCRYPTED: EncryptionAtRest
ENCRYPTION_AT_REST_DECLARED: EncryptionAtRest
ENCRYPTION_AT_REST_NOT_DECLARED: EncryptionAtRest
STORAGE_TEST_STEP_UNSPECIFIED: StorageTestStep
STORAGE_TEST_STEP_WRITE: StorageTestStep
STORAGE_TEST_STEP_READ: StorageTestStep
STORAGE_TEST_STEP_COMPARE: StorageTestStep
STORAGE_TEST_STEP_REMOVE: StorageTestStep
STORAGE_TEST_OUTCOME_UNSPECIFIED: StorageTestOutcome
STORAGE_TEST_OUTCOME_PASSED: StorageTestOutcome
STORAGE_TEST_OUTCOME_FAILED: StorageTestOutcome
STORAGE_TEST_OUTCOME_SKIPPED: StorageTestOutcome
STORAGE_FAULT_UNSPECIFIED: StorageFault
STORAGE_FAULT_UNREACHABLE: StorageFault
STORAGE_FAULT_TLS_FAILED: StorageFault
STORAGE_FAULT_REFUSED: StorageFault
STORAGE_FAULT_NOT_FOUND: StorageFault
STORAGE_FAULT_WRONG_ANSWER: StorageFault
STORAGE_FAULT_ADDRESS_NOT_ALLOWED: StorageFault

class Storage(_message.Message):
    __slots__ = ("name", "directory", "s3", "capacity_bytes", "create_time", "update_time", "etag", "replica_of", "tier", "switch_generation")
    NAME_FIELD_NUMBER: _ClassVar[int]
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    S3_FIELD_NUMBER: _ClassVar[int]
    CAPACITY_BYTES_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    REPLICA_OF_FIELD_NUMBER: _ClassVar[int]
    TIER_FIELD_NUMBER: _ClassVar[int]
    SWITCH_GENERATION_FIELD_NUMBER: _ClassVar[int]
    name: str
    directory: DirectoryStorage
    s3: S3Storage
    capacity_bytes: int
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    etag: str
    replica_of: str
    tier: StorageTier
    switch_generation: int
    def __init__(self, name: _Optional[str] = ..., directory: _Optional[_Union[DirectoryStorage, _Mapping]] = ..., s3: _Optional[_Union[S3Storage, _Mapping]] = ..., capacity_bytes: _Optional[int] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ..., replica_of: _Optional[str] = ..., tier: _Optional[_Union[StorageTier, str]] = ..., switch_generation: _Optional[int] = ...) -> None: ...

class ReplicaStatus(_message.Message):
    __slots__ = ("replica", "primary", "tier", "series_in_step", "series_pending", "series_copying", "series_damaged", "objects_damaged", "lag", "oldest_pending_time", "shares_bucket", "last_fault", "last_fault_time", "backfill_job", "recalls_in_progress", "counts_withheld")
    REPLICA_FIELD_NUMBER: _ClassVar[int]
    PRIMARY_FIELD_NUMBER: _ClassVar[int]
    TIER_FIELD_NUMBER: _ClassVar[int]
    SERIES_IN_STEP_FIELD_NUMBER: _ClassVar[int]
    SERIES_PENDING_FIELD_NUMBER: _ClassVar[int]
    SERIES_COPYING_FIELD_NUMBER: _ClassVar[int]
    SERIES_DAMAGED_FIELD_NUMBER: _ClassVar[int]
    OBJECTS_DAMAGED_FIELD_NUMBER: _ClassVar[int]
    LAG_FIELD_NUMBER: _ClassVar[int]
    OLDEST_PENDING_TIME_FIELD_NUMBER: _ClassVar[int]
    SHARES_BUCKET_FIELD_NUMBER: _ClassVar[int]
    LAST_FAULT_FIELD_NUMBER: _ClassVar[int]
    LAST_FAULT_TIME_FIELD_NUMBER: _ClassVar[int]
    BACKFILL_JOB_FIELD_NUMBER: _ClassVar[int]
    RECALLS_IN_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    replica: str
    primary: str
    tier: StorageTier
    series_in_step: int
    series_pending: int
    series_copying: int
    series_damaged: int
    objects_damaged: int
    lag: _duration_pb2.Duration
    oldest_pending_time: _timestamp_pb2.Timestamp
    shares_bucket: bool
    last_fault: StorageFault
    last_fault_time: _timestamp_pb2.Timestamp
    backfill_job: str
    recalls_in_progress: int
    counts_withheld: bool
    def __init__(self, replica: _Optional[str] = ..., primary: _Optional[str] = ..., tier: _Optional[_Union[StorageTier, str]] = ..., series_in_step: _Optional[int] = ..., series_pending: _Optional[int] = ..., series_copying: _Optional[int] = ..., series_damaged: _Optional[int] = ..., objects_damaged: _Optional[int] = ..., lag: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., oldest_pending_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., shares_bucket: _Optional[bool] = ..., last_fault: _Optional[_Union[StorageFault, str]] = ..., last_fault_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., backfill_job: _Optional[str] = ..., recalls_in_progress: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class DirectoryStorage(_message.Message):
    __slots__ = ("root", "path", "encrypted_at_rest_declared")
    ROOT_FIELD_NUMBER: _ClassVar[int]
    PATH_FIELD_NUMBER: _ClassVar[int]
    ENCRYPTED_AT_REST_DECLARED_FIELD_NUMBER: _ClassVar[int]
    root: str
    path: str
    encrypted_at_rest_declared: bool
    def __init__(self, root: _Optional[str] = ..., path: _Optional[str] = ..., encrypted_at_rest_declared: _Optional[bool] = ...) -> None: ...

class S3Storage(_message.Message):
    __slots__ = ("endpoint", "region", "bucket", "prefix", "path_style", "access_key_id", "secret_access_key", "secret_access_key_set", "purge_versions", "recall_days", "recall_tier")
    ENDPOINT_FIELD_NUMBER: _ClassVar[int]
    REGION_FIELD_NUMBER: _ClassVar[int]
    BUCKET_FIELD_NUMBER: _ClassVar[int]
    PREFIX_FIELD_NUMBER: _ClassVar[int]
    PATH_STYLE_FIELD_NUMBER: _ClassVar[int]
    ACCESS_KEY_ID_FIELD_NUMBER: _ClassVar[int]
    SECRET_ACCESS_KEY_FIELD_NUMBER: _ClassVar[int]
    SECRET_ACCESS_KEY_SET_FIELD_NUMBER: _ClassVar[int]
    PURGE_VERSIONS_FIELD_NUMBER: _ClassVar[int]
    RECALL_DAYS_FIELD_NUMBER: _ClassVar[int]
    RECALL_TIER_FIELD_NUMBER: _ClassVar[int]
    endpoint: str
    region: str
    bucket: str
    prefix: str
    path_style: bool
    access_key_id: str
    secret_access_key: str
    secret_access_key_set: bool
    purge_versions: bool
    recall_days: int
    recall_tier: S3RecallTier
    def __init__(self, endpoint: _Optional[str] = ..., region: _Optional[str] = ..., bucket: _Optional[str] = ..., prefix: _Optional[str] = ..., path_style: _Optional[bool] = ..., access_key_id: _Optional[str] = ..., secret_access_key: _Optional[str] = ..., secret_access_key_set: _Optional[bool] = ..., purge_versions: _Optional[bool] = ..., recall_days: _Optional[int] = ..., recall_tier: _Optional[_Union[S3RecallTier, str]] = ...) -> None: ...

class StorageTestResult(_message.Message):
    __slots__ = ("step", "outcome", "duration", "fault")
    STEP_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    DURATION_FIELD_NUMBER: _ClassVar[int]
    FAULT_FIELD_NUMBER: _ClassVar[int]
    step: StorageTestStep
    outcome: StorageTestOutcome
    duration: _duration_pb2.Duration
    fault: StorageFault
    def __init__(self, step: _Optional[_Union[StorageTestStep, str]] = ..., outcome: _Optional[_Union[StorageTestOutcome, str]] = ..., duration: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., fault: _Optional[_Union[StorageFault, str]] = ...) -> None: ...

class CreateStorageRequest(_message.Message):
    __slots__ = ("tenant", "storage", "validate_only", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    storage: Storage
    validate_only: bool
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., storage: _Optional[_Union[Storage, _Mapping]] = ..., validate_only: _Optional[bool] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreateStorageResponse(_message.Message):
    __slots__ = ("storage", "test")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    storage: Storage
    test: TestStorageResponse
    def __init__(self, storage: _Optional[_Union[Storage, _Mapping]] = ..., test: _Optional[_Union[TestStorageResponse, _Mapping]] = ...) -> None: ...

class GetStorageRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class GetStorageResponse(_message.Message):
    __slots__ = ("storage", "uses")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    USES_FIELD_NUMBER: _ClassVar[int]
    storage: Storage
    uses: StorageUses
    def __init__(self, storage: _Optional[_Union[Storage, _Mapping]] = ..., uses: _Optional[_Union[StorageUses, _Mapping]] = ...) -> None: ...

class StorageUses(_message.Message):
    __slots__ = ("receivers", "routing_receivers", "replicas", "archived_bytes", "archived_series", "counts_withheld")
    RECEIVERS_FIELD_NUMBER: _ClassVar[int]
    ROUTING_RECEIVERS_FIELD_NUMBER: _ClassVar[int]
    REPLICAS_FIELD_NUMBER: _ClassVar[int]
    ARCHIVED_BYTES_FIELD_NUMBER: _ClassVar[int]
    ARCHIVED_SERIES_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    receivers: _containers.RepeatedScalarFieldContainer[str]
    routing_receivers: _containers.RepeatedScalarFieldContainer[str]
    replicas: _containers.RepeatedScalarFieldContainer[str]
    archived_bytes: int
    archived_series: int
    counts_withheld: bool
    def __init__(self, receivers: _Optional[_Iterable[str]] = ..., routing_receivers: _Optional[_Iterable[str]] = ..., replicas: _Optional[_Iterable[str]] = ..., archived_bytes: _Optional[int] = ..., archived_series: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class ListStoragesRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListStoragesResponse(_message.Message):
    __slots__ = ("storages", "next_page_token")
    STORAGES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    storages: _containers.RepeatedCompositeFieldContainer[Storage]
    next_page_token: str
    def __init__(self, storages: _Optional[_Iterable[_Union[Storage, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UpdateStorageRequest(_message.Message):
    __slots__ = ("tenant", "storage", "update_mask", "validate_only", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    storage: Storage
    update_mask: _field_mask_pb2.FieldMask
    validate_only: bool
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., storage: _Optional[_Union[Storage, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., validate_only: _Optional[bool] = ..., etag: _Optional[str] = ...) -> None: ...

class UpdateStorageResponse(_message.Message):
    __slots__ = ("storage", "test")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    storage: Storage
    test: TestStorageResponse
    def __init__(self, storage: _Optional[_Union[Storage, _Mapping]] = ..., test: _Optional[_Union[TestStorageResponse, _Mapping]] = ...) -> None: ...

class DeleteStorageRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class DeleteStorageResponse(_message.Message):
    __slots__ = ("storage",)
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    storage: Storage
    def __init__(self, storage: _Optional[_Union[Storage, _Mapping]] = ...) -> None: ...

class TestStorageRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class TestStorageResponse(_message.Message):
    __slots__ = ("passed", "results")
    PASSED_FIELD_NUMBER: _ClassVar[int]
    RESULTS_FIELD_NUMBER: _ClassVar[int]
    passed: bool
    results: _containers.RepeatedCompositeFieldContainer[StorageTestResult]
    def __init__(self, passed: _Optional[bool] = ..., results: _Optional[_Iterable[_Union[StorageTestResult, _Mapping]]] = ...) -> None: ...
