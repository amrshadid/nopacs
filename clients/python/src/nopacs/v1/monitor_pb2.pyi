import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import access_pb2 as _access_pb2
from nopacs.v1 import audit_seal_pb2 as _audit_seal_pb2
from nopacs.v1 import backup_pb2 as _backup_pb2
from nopacs.v1 import correction_pb2 as _correction_pb2
from nopacs.v1 import download_pb2 as _download_pb2
from nopacs.v1 import job_pb2 as _job_pb2
from nopacs.v1 import prepared_pb2 as _prepared_pb2
from nopacs.v1 import quarantine_pb2 as _quarantine_pb2
from nopacs.v1 import reception_pb2 as _reception_pb2
from nopacs.v1 import receiver_pb2 as _receiver_pb2
from nopacs.v1 import rejection_pb2 as _rejection_pb2
from nopacs.v1 import retention_pb2 as _retention_pb2
from nopacs.v1 import scope_pb2 as _scope_pb2
from nopacs.v1 import sender_pb2 as _sender_pb2
from nopacs.v1 import storage_pb2 as _storage_pb2
from nopacs.v1 import study_link_pb2 as _study_link_pb2
from nopacs.v1 import tenant_pb2 as _tenant_pb2
from nopacs.v1 import topic_pb2 as _topic_pb2
from nopacs.v1 import worklist_pb2 as _worklist_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class StorageVersioning(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_VERSIONING_UNSPECIFIED: _ClassVar[StorageVersioning]
    STORAGE_VERSIONING_DIRECTORY: _ClassVar[StorageVersioning]
    STORAGE_VERSIONING_OFF: _ClassVar[StorageVersioning]
    STORAGE_VERSIONING_ENABLED: _ClassVar[StorageVersioning]
    STORAGE_VERSIONING_SUSPENDED: _ClassVar[StorageVersioning]
    STORAGE_VERSIONING_UNKNOWN: _ClassVar[StorageVersioning]

class EventType(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    EVENT_TYPE_UNSPECIFIED: _ClassVar[EventType]
    EVENT_TYPE_ASSOCIATION_FAILED: _ClassVar[EventType]
    EVENT_TYPE_RECEPTION_STEP: _ClassVar[EventType]
    EVENT_TYPE_FILE_QUARANTINED: _ClassVar[EventType]
    EVENT_TYPE_QUARANTINE_DECIDED: _ClassVar[EventType]
    EVENT_TYPE_RECEIVER_HEALTH: _ClassVar[EventType]
    EVENT_TYPE_STORAGE_SPACE: _ClassVar[EventType]
    EVENT_TYPE_FRAMES_ADDED: _ClassVar[EventType]
    EVENT_TYPE_JOB_STEP: _ClassVar[EventType]
    EVENT_TYPE_JOB_PROGRESS: _ClassVar[EventType]
    EVENT_TYPE_SENDER_HEALTH: _ClassVar[EventType]
    EVENT_TYPE_SCRUB_FINDING: _ClassVar[EventType]
    EVENT_TYPE_CATALOG_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_CATALOG_REBUILT: _ClassVar[EventType]
    EVENT_TYPE_REPLICA_BEHIND: _ClassVar[EventType]
    EVENT_TYPE_STORAGE_SWITCHED: _ClassVar[EventType]
    EVENT_TYPE_HOLD_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_RETENTION_CLOCK: _ClassVar[EventType]
    EVENT_TYPE_QUARANTINE_AGING: _ClassVar[EventType]
    EVENT_TYPE_SENDER_ALLOW_IDENTIFIED: _ClassVar[EventType]
    EVENT_TYPE_QUOTA: _ClassVar[EventType]
    EVENT_TYPE_STUDY_MOVED: _ClassVar[EventType]
    EVENT_TYPE_PATIENT_MERGED: _ClassVar[EventType]
    EVENT_TYPE_STUDY_SETTLED: _ClassVar[EventType]
    EVENT_TYPE_WEBHOOK_HEALTH: _ClassVar[EventType]
    EVENT_TYPE_QR_REFUSED: _ClassVar[EventType]
    EVENT_TYPE_COMMITMENT_REQUESTED: _ClassVar[EventType]
    EVENT_TYPE_COMMITMENT_ANSWERED: _ClassVar[EventType]
    EVENT_TYPE_COMMITMENT_REFUSED: _ClassVar[EventType]
    EVENT_TYPE_WORKLIST_STEP_CREATED: _ClassVar[EventType]
    EVENT_TYPE_WORKLIST_STEP_UPDATED: _ClassVar[EventType]
    EVENT_TYPE_WORKLIST_STEP_CANCELED: _ClassVar[EventType]
    EVENT_TYPE_WORKLIST_STEP_REMOVED: _ClassVar[EventType]
    EVENT_TYPE_WORKLIST_REFUSED: _ClassVar[EventType]
    EVENT_TYPE_MPPS_IN_PROGRESS: _ClassVar[EventType]
    EVENT_TYPE_MPPS_COMPLETED: _ClassVar[EventType]
    EVENT_TYPE_MPPS_DISCONTINUED: _ClassVar[EventType]
    EVENT_TYPE_STUDY_COMPLETED: _ClassVar[EventType]
    EVENT_TYPE_RETENTION_DUE: _ClassVar[EventType]
    EVENT_TYPE_KEY_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_GRANT_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_TENANT_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_CONFIG_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_MPPS_EXPIRED: _ClassVar[EventType]
    EVENT_TYPE_RECEPTION_PROGRESS: _ClassVar[EventType]
    EVENT_TYPE_TOPICS_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_REJECTION_RECEIVED: _ClassVar[EventType]
    EVENT_TYPE_REJECTION_APPLIED: _ClassVar[EventType]
    EVENT_TYPE_REJECTION_IGNORED: _ClassVar[EventType]
    EVENT_TYPE_REJECTION_WITHDRAWN: _ClassVar[EventType]
    EVENT_TYPE_REJECTION_EXPIRED: _ClassVar[EventType]
    EVENT_TYPE_DOWNLOAD_READY: _ClassVar[EventType]
    EVENT_TYPE_DOWNLOAD_EXPIRED: _ClassVar[EventType]
    EVENT_TYPE_DOWNLOAD_REVOKED: _ClassVar[EventType]
    EVENT_TYPE_DOWNLOAD_GONE: _ClassVar[EventType]
    EVENT_TYPE_STUDY_LINK_MADE: _ClassVar[EventType]
    EVENT_TYPE_STUDY_LINK_REVOKED: _ClassVar[EventType]
    EVENT_TYPE_STUDY_LINK_EXPIRED: _ClassVar[EventType]
    EVENT_TYPE_BACKUP_ENDED: _ClassVar[EventType]
    EVENT_TYPE_STUDY_PREPARED: _ClassVar[EventType]
    EVENT_TYPE_PREPARED_CHANGED: _ClassVar[EventType]
    EVENT_TYPE_STUDY_FILLED: _ClassVar[EventType]
    EVENT_TYPE_PREPARED_EXPIRED: _ClassVar[EventType]
    EVENT_TYPE_PREPARED_REMOVED: _ClassVar[EventType]
    EVENT_TYPE_FILES_DROPPED: _ClassVar[EventType]

class WorklistOperation(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WORKLIST_OPERATION_UNSPECIFIED: _ClassVar[WorklistOperation]
    WORKLIST_OPERATION_ASSOCIATE: _ClassVar[WorklistOperation]
    WORKLIST_OPERATION_FIND: _ClassVar[WorklistOperation]
    WORKLIST_OPERATION_MPPS: _ClassVar[WorklistOperation]

class WorklistRefusal(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WORKLIST_REFUSAL_UNSPECIFIED: _ClassVar[WorklistRefusal]
    WORKLIST_REFUSAL_NOT_LISTED: _ClassVar[WorklistRefusal]
    WORKLIST_REFUSAL_TLS_REQUIRED: _ClassVar[WorklistRefusal]
    WORKLIST_REFUSAL_CALLER_ASSOCIATIONS: _ClassVar[WorklistRefusal]
    WORKLIST_REFUSAL_CALLER_FINDS: _ClassVar[WorklistRefusal]
    WORKLIST_REFUSAL_SERVICE_OFF: _ClassVar[WorklistRefusal]

class WorklistRemoval(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WORKLIST_REMOVAL_UNSPECIFIED: _ClassVar[WorklistRemoval]
    WORKLIST_REMOVAL_KEPT: _ClassVar[WorklistRemoval]
    WORKLIST_REMOVAL_EXPIRED: _ClassVar[WorklistRemoval]
    WORKLIST_REMOVAL_CANCELED: _ClassVar[WorklistRemoval]

class CommitmentOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    COMMITMENT_OUTCOME_UNSPECIFIED: _ClassVar[CommitmentOutcome]
    COMMITMENT_OUTCOME_REPORTED: _ClassVar[CommitmentOutcome]
    COMMITMENT_OUTCOME_UNDELIVERED: _ClassVar[CommitmentOutcome]

class CommitmentRefusal(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    COMMITMENT_REFUSAL_UNSPECIFIED: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_NOT_LISTED: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_TLS_REQUIRED: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_MALFORMED: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_DUPLICATE_TRANSACTION: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_NO_DESTINATION: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_NOT_READY: _ClassVar[CommitmentRefusal]
    COMMITMENT_REFUSAL_LIMIT: _ClassVar[CommitmentRefusal]

class QrRefusal(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    QR_REFUSAL_UNSPECIFIED: _ClassVar[QrRefusal]
    QR_REFUSAL_NOT_LISTED: _ClassVar[QrRefusal]
    QR_REFUSAL_TLS_REQUIRED: _ClassVar[QrRefusal]
    QR_REFUSAL_CALLER_ASSOCIATIONS: _ClassVar[QrRefusal]
    QR_REFUSAL_CALLER_FINDS: _ClassVar[QrRefusal]

class QrOperation(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    QR_OPERATION_UNSPECIFIED: _ClassVar[QrOperation]
    QR_OPERATION_ASSOCIATE: _ClassVar[QrOperation]
    QR_OPERATION_FIND: _ClassVar[QrOperation]
    QR_OPERATION_MOVE: _ClassVar[QrOperation]
    QR_OPERATION_GET: _ClassVar[QrOperation]

class AssociationFailure(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ASSOCIATION_FAILURE_UNSPECIFIED: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_CALLER_NOT_ALLOWED: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_CALLED_AE_TITLE_NOT_RECOGNIZED: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_NO_ACCEPTABLE_CONTEXT: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_NEARLY_FULL: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_TENANT_NOT_READY: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_TLS_FAILED: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_PROTOCOL_ERROR: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_INCOMING_LIMIT: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_STORAGE_SWITCHING: _ClassVar[AssociationFailure]
    ASSOCIATION_FAILURE_RECEIVER_UNAVAILABLE: _ClassVar[AssociationFailure]

class StorageSpaceState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STORAGE_SPACE_STATE_UNSPECIFIED: _ClassVar[StorageSpaceState]
    STORAGE_SPACE_STATE_NEARLY_FULL: _ClassVar[StorageSpaceState]
    STORAGE_SPACE_STATE_RECOVERED: _ClassVar[StorageSpaceState]

class KeyChange(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    KEY_CHANGE_UNSPECIFIED: _ClassVar[KeyChange]
    KEY_CHANGE_CREATED: _ClassVar[KeyChange]
    KEY_CHANGE_REVOKED: _ClassVar[KeyChange]
    KEY_CHANGE_ROTATED: _ClassVar[KeyChange]
    KEY_CHANGE_RULES_CHANGED: _ClassVar[KeyChange]
    KEY_CHANGE_EXTENDED: _ClassVar[KeyChange]
    KEY_CHANGE_SUSPENDED: _ClassVar[KeyChange]
    KEY_CHANGE_REINSTATED: _ClassVar[KeyChange]
    KEY_CHANGE_EXPIRING: _ClassVar[KeyChange]
    KEY_CHANGE_EXPIRED: _ClassVar[KeyChange]
    KEY_CHANGE_BLOCKED: _ClassVar[KeyChange]
    KEY_CHANGE_REQUESTED: _ClassVar[KeyChange]

class GrantChange(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    GRANT_CHANGE_UNSPECIFIED: _ClassVar[GrantChange]
    GRANT_CHANGE_SET: _ClassVar[GrantChange]
    GRANT_CHANGE_REMOVED: _ClassVar[GrantChange]

class TenantChange(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TENANT_CHANGE_UNSPECIFIED: _ClassVar[TenantChange]
    TENANT_CHANGE_CREATED: _ClassVar[TenantChange]
    TENANT_CHANGE_REMOVED: _ClassVar[TenantChange]
    TENANT_CHANGE_STATE_CHANGED: _ClassVar[TenantChange]

class ConfigKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CONFIG_KIND_UNSPECIFIED: _ClassVar[ConfigKind]
    CONFIG_KIND_STORAGE: _ClassVar[ConfigKind]
    CONFIG_KIND_RECEIVER: _ClassVar[ConfigKind]
    CONFIG_KIND_SENDER: _ClassVar[ConfigKind]
    CONFIG_KIND_NODE: _ClassVar[ConfigKind]
    CONFIG_KIND_WEBHOOK: _ClassVar[ConfigKind]
    CONFIG_KIND_ROUTE: _ClassVar[ConfigKind]
    CONFIG_KIND_RETENTION_RULE: _ClassVar[ConfigKind]
    CONFIG_KIND_PROFILE: _ClassVar[ConfigKind]
    CONFIG_KIND_PIXEL_TEMPLATE: _ClassVar[ConfigKind]
    CONFIG_KIND_SETTING: _ClassVar[ConfigKind]
    CONFIG_KIND_BACKUP_BUCKET: _ClassVar[ConfigKind]

class ConfigChange(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CONFIG_CHANGE_UNSPECIFIED: _ClassVar[ConfigChange]
    CONFIG_CHANGE_CREATED: _ClassVar[ConfigChange]
    CONFIG_CHANGE_UPDATED: _ClassVar[ConfigChange]
    CONFIG_CHANGE_REMOVED: _ClassVar[ConfigChange]

class WebhookState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WEBHOOK_STATE_UNSPECIFIED: _ClassVar[WebhookState]
    WEBHOOK_STATE_ACTIVE: _ClassVar[WebhookState]
    WEBHOOK_STATE_PAUSED: _ClassVar[WebhookState]
    WEBHOOK_STATE_EXPIRED: _ClassVar[WebhookState]
    WEBHOOK_STATE_DISABLED: _ClassVar[WebhookState]

class WebhookReason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WEBHOOK_REASON_UNSPECIFIED: _ClassVar[WebhookReason]
    WEBHOOK_REASON_REQUESTED: _ClassVar[WebhookReason]
    WEBHOOK_REASON_ATTEMPTS_RAN_OUT: _ClassVar[WebhookReason]
    WEBHOOK_REASON_CURSOR_EXPIRED: _ClassVar[WebhookReason]
    WEBHOOK_REASON_GONE: _ClassVar[WebhookReason]
    WEBHOOK_REASON_BODY_TOO_LARGE: _ClassVar[WebhookReason]
    WEBHOOK_REASON_CREDENTIAL_LEFT_OUT: _ClassVar[WebhookReason]
STORAGE_VERSIONING_UNSPECIFIED: StorageVersioning
STORAGE_VERSIONING_DIRECTORY: StorageVersioning
STORAGE_VERSIONING_OFF: StorageVersioning
STORAGE_VERSIONING_ENABLED: StorageVersioning
STORAGE_VERSIONING_SUSPENDED: StorageVersioning
STORAGE_VERSIONING_UNKNOWN: StorageVersioning
EVENT_TYPE_UNSPECIFIED: EventType
EVENT_TYPE_ASSOCIATION_FAILED: EventType
EVENT_TYPE_RECEPTION_STEP: EventType
EVENT_TYPE_FILE_QUARANTINED: EventType
EVENT_TYPE_QUARANTINE_DECIDED: EventType
EVENT_TYPE_RECEIVER_HEALTH: EventType
EVENT_TYPE_STORAGE_SPACE: EventType
EVENT_TYPE_FRAMES_ADDED: EventType
EVENT_TYPE_JOB_STEP: EventType
EVENT_TYPE_JOB_PROGRESS: EventType
EVENT_TYPE_SENDER_HEALTH: EventType
EVENT_TYPE_SCRUB_FINDING: EventType
EVENT_TYPE_CATALOG_CHANGED: EventType
EVENT_TYPE_CATALOG_REBUILT: EventType
EVENT_TYPE_REPLICA_BEHIND: EventType
EVENT_TYPE_STORAGE_SWITCHED: EventType
EVENT_TYPE_HOLD_CHANGED: EventType
EVENT_TYPE_RETENTION_CLOCK: EventType
EVENT_TYPE_QUARANTINE_AGING: EventType
EVENT_TYPE_SENDER_ALLOW_IDENTIFIED: EventType
EVENT_TYPE_QUOTA: EventType
EVENT_TYPE_STUDY_MOVED: EventType
EVENT_TYPE_PATIENT_MERGED: EventType
EVENT_TYPE_STUDY_SETTLED: EventType
EVENT_TYPE_WEBHOOK_HEALTH: EventType
EVENT_TYPE_QR_REFUSED: EventType
EVENT_TYPE_COMMITMENT_REQUESTED: EventType
EVENT_TYPE_COMMITMENT_ANSWERED: EventType
EVENT_TYPE_COMMITMENT_REFUSED: EventType
EVENT_TYPE_WORKLIST_STEP_CREATED: EventType
EVENT_TYPE_WORKLIST_STEP_UPDATED: EventType
EVENT_TYPE_WORKLIST_STEP_CANCELED: EventType
EVENT_TYPE_WORKLIST_STEP_REMOVED: EventType
EVENT_TYPE_WORKLIST_REFUSED: EventType
EVENT_TYPE_MPPS_IN_PROGRESS: EventType
EVENT_TYPE_MPPS_COMPLETED: EventType
EVENT_TYPE_MPPS_DISCONTINUED: EventType
EVENT_TYPE_STUDY_COMPLETED: EventType
EVENT_TYPE_RETENTION_DUE: EventType
EVENT_TYPE_KEY_CHANGED: EventType
EVENT_TYPE_GRANT_CHANGED: EventType
EVENT_TYPE_TENANT_CHANGED: EventType
EVENT_TYPE_CONFIG_CHANGED: EventType
EVENT_TYPE_MPPS_EXPIRED: EventType
EVENT_TYPE_RECEPTION_PROGRESS: EventType
EVENT_TYPE_TOPICS_CHANGED: EventType
EVENT_TYPE_REJECTION_RECEIVED: EventType
EVENT_TYPE_REJECTION_APPLIED: EventType
EVENT_TYPE_REJECTION_IGNORED: EventType
EVENT_TYPE_REJECTION_WITHDRAWN: EventType
EVENT_TYPE_REJECTION_EXPIRED: EventType
EVENT_TYPE_DOWNLOAD_READY: EventType
EVENT_TYPE_DOWNLOAD_EXPIRED: EventType
EVENT_TYPE_DOWNLOAD_REVOKED: EventType
EVENT_TYPE_DOWNLOAD_GONE: EventType
EVENT_TYPE_STUDY_LINK_MADE: EventType
EVENT_TYPE_STUDY_LINK_REVOKED: EventType
EVENT_TYPE_STUDY_LINK_EXPIRED: EventType
EVENT_TYPE_BACKUP_ENDED: EventType
EVENT_TYPE_STUDY_PREPARED: EventType
EVENT_TYPE_PREPARED_CHANGED: EventType
EVENT_TYPE_STUDY_FILLED: EventType
EVENT_TYPE_PREPARED_EXPIRED: EventType
EVENT_TYPE_PREPARED_REMOVED: EventType
EVENT_TYPE_FILES_DROPPED: EventType
WORKLIST_OPERATION_UNSPECIFIED: WorklistOperation
WORKLIST_OPERATION_ASSOCIATE: WorklistOperation
WORKLIST_OPERATION_FIND: WorklistOperation
WORKLIST_OPERATION_MPPS: WorklistOperation
WORKLIST_REFUSAL_UNSPECIFIED: WorklistRefusal
WORKLIST_REFUSAL_NOT_LISTED: WorklistRefusal
WORKLIST_REFUSAL_TLS_REQUIRED: WorklistRefusal
WORKLIST_REFUSAL_CALLER_ASSOCIATIONS: WorklistRefusal
WORKLIST_REFUSAL_CALLER_FINDS: WorklistRefusal
WORKLIST_REFUSAL_SERVICE_OFF: WorklistRefusal
WORKLIST_REMOVAL_UNSPECIFIED: WorklistRemoval
WORKLIST_REMOVAL_KEPT: WorklistRemoval
WORKLIST_REMOVAL_EXPIRED: WorklistRemoval
WORKLIST_REMOVAL_CANCELED: WorklistRemoval
COMMITMENT_OUTCOME_UNSPECIFIED: CommitmentOutcome
COMMITMENT_OUTCOME_REPORTED: CommitmentOutcome
COMMITMENT_OUTCOME_UNDELIVERED: CommitmentOutcome
COMMITMENT_REFUSAL_UNSPECIFIED: CommitmentRefusal
COMMITMENT_REFUSAL_NOT_LISTED: CommitmentRefusal
COMMITMENT_REFUSAL_TLS_REQUIRED: CommitmentRefusal
COMMITMENT_REFUSAL_MALFORMED: CommitmentRefusal
COMMITMENT_REFUSAL_DUPLICATE_TRANSACTION: CommitmentRefusal
COMMITMENT_REFUSAL_NO_DESTINATION: CommitmentRefusal
COMMITMENT_REFUSAL_NOT_READY: CommitmentRefusal
COMMITMENT_REFUSAL_LIMIT: CommitmentRefusal
QR_REFUSAL_UNSPECIFIED: QrRefusal
QR_REFUSAL_NOT_LISTED: QrRefusal
QR_REFUSAL_TLS_REQUIRED: QrRefusal
QR_REFUSAL_CALLER_ASSOCIATIONS: QrRefusal
QR_REFUSAL_CALLER_FINDS: QrRefusal
QR_OPERATION_UNSPECIFIED: QrOperation
QR_OPERATION_ASSOCIATE: QrOperation
QR_OPERATION_FIND: QrOperation
QR_OPERATION_MOVE: QrOperation
QR_OPERATION_GET: QrOperation
ASSOCIATION_FAILURE_UNSPECIFIED: AssociationFailure
ASSOCIATION_FAILURE_CALLER_NOT_ALLOWED: AssociationFailure
ASSOCIATION_FAILURE_CALLED_AE_TITLE_NOT_RECOGNIZED: AssociationFailure
ASSOCIATION_FAILURE_NO_ACCEPTABLE_CONTEXT: AssociationFailure
ASSOCIATION_FAILURE_NEARLY_FULL: AssociationFailure
ASSOCIATION_FAILURE_TENANT_NOT_READY: AssociationFailure
ASSOCIATION_FAILURE_TLS_FAILED: AssociationFailure
ASSOCIATION_FAILURE_PROTOCOL_ERROR: AssociationFailure
ASSOCIATION_FAILURE_INCOMING_LIMIT: AssociationFailure
ASSOCIATION_FAILURE_STORAGE_SWITCHING: AssociationFailure
ASSOCIATION_FAILURE_RECEIVER_UNAVAILABLE: AssociationFailure
STORAGE_SPACE_STATE_UNSPECIFIED: StorageSpaceState
STORAGE_SPACE_STATE_NEARLY_FULL: StorageSpaceState
STORAGE_SPACE_STATE_RECOVERED: StorageSpaceState
KEY_CHANGE_UNSPECIFIED: KeyChange
KEY_CHANGE_CREATED: KeyChange
KEY_CHANGE_REVOKED: KeyChange
KEY_CHANGE_ROTATED: KeyChange
KEY_CHANGE_RULES_CHANGED: KeyChange
KEY_CHANGE_EXTENDED: KeyChange
KEY_CHANGE_SUSPENDED: KeyChange
KEY_CHANGE_REINSTATED: KeyChange
KEY_CHANGE_EXPIRING: KeyChange
KEY_CHANGE_EXPIRED: KeyChange
KEY_CHANGE_BLOCKED: KeyChange
KEY_CHANGE_REQUESTED: KeyChange
GRANT_CHANGE_UNSPECIFIED: GrantChange
GRANT_CHANGE_SET: GrantChange
GRANT_CHANGE_REMOVED: GrantChange
TENANT_CHANGE_UNSPECIFIED: TenantChange
TENANT_CHANGE_CREATED: TenantChange
TENANT_CHANGE_REMOVED: TenantChange
TENANT_CHANGE_STATE_CHANGED: TenantChange
CONFIG_KIND_UNSPECIFIED: ConfigKind
CONFIG_KIND_STORAGE: ConfigKind
CONFIG_KIND_RECEIVER: ConfigKind
CONFIG_KIND_SENDER: ConfigKind
CONFIG_KIND_NODE: ConfigKind
CONFIG_KIND_WEBHOOK: ConfigKind
CONFIG_KIND_ROUTE: ConfigKind
CONFIG_KIND_RETENTION_RULE: ConfigKind
CONFIG_KIND_PROFILE: ConfigKind
CONFIG_KIND_PIXEL_TEMPLATE: ConfigKind
CONFIG_KIND_SETTING: ConfigKind
CONFIG_KIND_BACKUP_BUCKET: ConfigKind
CONFIG_CHANGE_UNSPECIFIED: ConfigChange
CONFIG_CHANGE_CREATED: ConfigChange
CONFIG_CHANGE_UPDATED: ConfigChange
CONFIG_CHANGE_REMOVED: ConfigChange
WEBHOOK_STATE_UNSPECIFIED: WebhookState
WEBHOOK_STATE_ACTIVE: WebhookState
WEBHOOK_STATE_PAUSED: WebhookState
WEBHOOK_STATE_EXPIRED: WebhookState
WEBHOOK_STATE_DISABLED: WebhookState
WEBHOOK_REASON_UNSPECIFIED: WebhookReason
WEBHOOK_REASON_REQUESTED: WebhookReason
WEBHOOK_REASON_ATTEMPTS_RAN_OUT: WebhookReason
WEBHOOK_REASON_CURSOR_EXPIRED: WebhookReason
WEBHOOK_REASON_GONE: WebhookReason
WEBHOOK_REASON_BODY_TOO_LARGE: WebhookReason
WEBHOOK_REASON_CREDENTIAL_LEFT_OUT: WebhookReason

class ReceptionStepCount(_message.Message):
    __slots__ = ("step", "receptions")
    STEP_FIELD_NUMBER: _ClassVar[int]
    RECEPTIONS_FIELD_NUMBER: _ClassVar[int]
    step: _reception_pb2.ReceptionStep
    receptions: int
    def __init__(self, step: _Optional[_Union[_reception_pb2.ReceptionStep, str]] = ..., receptions: _Optional[int] = ...) -> None: ...

class TenantCounts(_message.Message):
    __slots__ = ("patients", "studies", "series", "instances", "quarantined_files", "quarantined_bytes", "receptions_in_progress", "incoming_bytes", "jobs_in_progress", "counts_withheld")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    QUARANTINED_FILES_FIELD_NUMBER: _ClassVar[int]
    QUARANTINED_BYTES_FIELD_NUMBER: _ClassVar[int]
    RECEPTIONS_IN_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    INCOMING_BYTES_FIELD_NUMBER: _ClassVar[int]
    JOBS_IN_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    patients: int
    studies: int
    series: int
    instances: int
    quarantined_files: int
    quarantined_bytes: int
    receptions_in_progress: _containers.RepeatedCompositeFieldContainer[ReceptionStepCount]
    incoming_bytes: int
    jobs_in_progress: _containers.RepeatedCompositeFieldContainer[JobStateCount]
    counts_withheld: bool
    def __init__(self, patients: _Optional[int] = ..., studies: _Optional[int] = ..., series: _Optional[int] = ..., instances: _Optional[int] = ..., quarantined_files: _Optional[int] = ..., quarantined_bytes: _Optional[int] = ..., receptions_in_progress: _Optional[_Iterable[_Union[ReceptionStepCount, _Mapping]]] = ..., incoming_bytes: _Optional[int] = ..., jobs_in_progress: _Optional[_Iterable[_Union[JobStateCount, _Mapping]]] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class JobStateCount(_message.Message):
    __slots__ = ("state", "jobs")
    STATE_FIELD_NUMBER: _ClassVar[int]
    JOBS_FIELD_NUMBER: _ClassVar[int]
    state: _job_pb2.JobState
    jobs: int
    def __init__(self, state: _Optional[_Union[_job_pb2.JobState, str]] = ..., jobs: _Optional[int] = ...) -> None: ...

class SenderStatus(_message.Message):
    __slots__ = ("sender", "health", "open_associations")
    SENDER_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    OPEN_ASSOCIATIONS_FIELD_NUMBER: _ClassVar[int]
    sender: str
    health: _sender_pb2.SenderHealth
    open_associations: int
    def __init__(self, sender: _Optional[str] = ..., health: _Optional[_Union[_sender_pb2.SenderHealth, _Mapping]] = ..., open_associations: _Optional[int] = ...) -> None: ...

class Throughput(_message.Message):
    __slots__ = ("files_received_per_second", "bytes_received_per_second", "files_archived_per_second", "bytes_archived_per_second", "counts_withheld")
    FILES_RECEIVED_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    BYTES_RECEIVED_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    FILES_ARCHIVED_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    BYTES_ARCHIVED_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    files_received_per_second: float
    bytes_received_per_second: float
    files_archived_per_second: float
    bytes_archived_per_second: float
    counts_withheld: bool
    def __init__(self, files_received_per_second: _Optional[float] = ..., bytes_received_per_second: _Optional[float] = ..., files_archived_per_second: _Optional[float] = ..., bytes_archived_per_second: _Optional[float] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class StorageStatus(_message.Message):
    __slots__ = ("storage", "used_bytes", "free_bytes", "capacity_bytes", "nearly_full", "versioning", "object_lock", "tier", "replica_of", "switching", "last_switch_time", "switch_generation", "encryption_at_rest", "encryption_algorithm", "coverage", "counts_withheld")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    USED_BYTES_FIELD_NUMBER: _ClassVar[int]
    FREE_BYTES_FIELD_NUMBER: _ClassVar[int]
    CAPACITY_BYTES_FIELD_NUMBER: _ClassVar[int]
    NEARLY_FULL_FIELD_NUMBER: _ClassVar[int]
    VERSIONING_FIELD_NUMBER: _ClassVar[int]
    OBJECT_LOCK_FIELD_NUMBER: _ClassVar[int]
    TIER_FIELD_NUMBER: _ClassVar[int]
    REPLICA_OF_FIELD_NUMBER: _ClassVar[int]
    SWITCHING_FIELD_NUMBER: _ClassVar[int]
    LAST_SWITCH_TIME_FIELD_NUMBER: _ClassVar[int]
    SWITCH_GENERATION_FIELD_NUMBER: _ClassVar[int]
    ENCRYPTION_AT_REST_FIELD_NUMBER: _ClassVar[int]
    ENCRYPTION_ALGORITHM_FIELD_NUMBER: _ClassVar[int]
    COVERAGE_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    storage: str
    used_bytes: int
    free_bytes: int
    capacity_bytes: int
    nearly_full: bool
    versioning: StorageVersioning
    object_lock: bool
    tier: _storage_pb2.StorageTier
    replica_of: str
    switching: bool
    last_switch_time: _timestamp_pb2.Timestamp
    switch_generation: int
    encryption_at_rest: _storage_pb2.EncryptionAtRest
    encryption_algorithm: str
    coverage: ScrubCoverage
    counts_withheld: bool
    def __init__(self, storage: _Optional[str] = ..., used_bytes: _Optional[int] = ..., free_bytes: _Optional[int] = ..., capacity_bytes: _Optional[int] = ..., nearly_full: _Optional[bool] = ..., versioning: _Optional[_Union[StorageVersioning, str]] = ..., object_lock: _Optional[bool] = ..., tier: _Optional[_Union[_storage_pb2.StorageTier, str]] = ..., replica_of: _Optional[str] = ..., switching: _Optional[bool] = ..., last_switch_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., switch_generation: _Optional[int] = ..., encryption_at_rest: _Optional[_Union[_storage_pb2.EncryptionAtRest, str]] = ..., encryption_algorithm: _Optional[str] = ..., coverage: _Optional[_Union[ScrubCoverage, _Mapping]] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class ScrubCoverage(_message.Message):
    __slots__ = ("objects", "verified", "share", "presence_only", "oldest_unverified", "overdue")
    OBJECTS_FIELD_NUMBER: _ClassVar[int]
    VERIFIED_FIELD_NUMBER: _ClassVar[int]
    SHARE_FIELD_NUMBER: _ClassVar[int]
    PRESENCE_ONLY_FIELD_NUMBER: _ClassVar[int]
    OLDEST_UNVERIFIED_FIELD_NUMBER: _ClassVar[int]
    OVERDUE_FIELD_NUMBER: _ClassVar[int]
    objects: int
    verified: int
    share: float
    presence_only: int
    oldest_unverified: _duration_pb2.Duration
    overdue: int
    def __init__(self, objects: _Optional[int] = ..., verified: _Optional[int] = ..., share: _Optional[float] = ..., presence_only: _Optional[int] = ..., oldest_unverified: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., overdue: _Optional[int] = ...) -> None: ...

class RecallCounts(_message.Message):
    __slots__ = ("requested", "in_progress", "online", "failed", "units_waiting", "counts_withheld")
    REQUESTED_FIELD_NUMBER: _ClassVar[int]
    IN_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    ONLINE_FIELD_NUMBER: _ClassVar[int]
    FAILED_FIELD_NUMBER: _ClassVar[int]
    UNITS_WAITING_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    requested: int
    in_progress: int
    online: int
    failed: int
    units_waiting: int
    counts_withheld: bool
    def __init__(self, requested: _Optional[int] = ..., in_progress: _Optional[int] = ..., online: _Optional[int] = ..., failed: _Optional[int] = ..., units_waiting: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class ReceiverStatus(_message.Message):
    __slots__ = ("receiver", "health", "any_caller")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    ANY_CALLER_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    health: _receiver_pb2.ReceiverHealth
    any_caller: bool
    def __init__(self, receiver: _Optional[str] = ..., health: _Optional[_Union[_receiver_pb2.ReceiverHealth, _Mapping]] = ..., any_caller: _Optional[bool] = ...) -> None: ...

class TenantStatus(_message.Message):
    __slots__ = ("tenant", "database_state", "database_state_time", "event_cursor", "counts", "throughput", "storages", "receivers", "incoming_limit_bytes", "senders", "last_scrub", "open_findings", "audit_seal", "pending_deletions", "pending_deletion_bytes", "event_history", "owner_generation", "unresolved_corrections", "replicas", "recalls", "retention", "quarantine", "quota", "counts_withheld")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    DATABASE_STATE_FIELD_NUMBER: _ClassVar[int]
    DATABASE_STATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EVENT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    THROUGHPUT_FIELD_NUMBER: _ClassVar[int]
    STORAGES_FIELD_NUMBER: _ClassVar[int]
    RECEIVERS_FIELD_NUMBER: _ClassVar[int]
    INCOMING_LIMIT_BYTES_FIELD_NUMBER: _ClassVar[int]
    SENDERS_FIELD_NUMBER: _ClassVar[int]
    LAST_SCRUB_FIELD_NUMBER: _ClassVar[int]
    OPEN_FINDINGS_FIELD_NUMBER: _ClassVar[int]
    AUDIT_SEAL_FIELD_NUMBER: _ClassVar[int]
    PENDING_DELETIONS_FIELD_NUMBER: _ClassVar[int]
    PENDING_DELETION_BYTES_FIELD_NUMBER: _ClassVar[int]
    EVENT_HISTORY_FIELD_NUMBER: _ClassVar[int]
    OWNER_GENERATION_FIELD_NUMBER: _ClassVar[int]
    UNRESOLVED_CORRECTIONS_FIELD_NUMBER: _ClassVar[int]
    REPLICAS_FIELD_NUMBER: _ClassVar[int]
    RECALLS_FIELD_NUMBER: _ClassVar[int]
    RETENTION_FIELD_NUMBER: _ClassVar[int]
    QUARANTINE_FIELD_NUMBER: _ClassVar[int]
    QUOTA_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    database_state: _tenant_pb2.TenantState
    database_state_time: _timestamp_pb2.Timestamp
    event_cursor: str
    counts: TenantCounts
    throughput: Throughput
    storages: _containers.RepeatedCompositeFieldContainer[StorageStatus]
    receivers: _containers.RepeatedCompositeFieldContainer[ReceiverStatus]
    incoming_limit_bytes: int
    senders: _containers.RepeatedCompositeFieldContainer[SenderStatus]
    last_scrub: ScrubSummary
    open_findings: _containers.RepeatedCompositeFieldContainer[ScrubFindingCount]
    audit_seal: _audit_seal_pb2.AuditSealStatus
    pending_deletions: int
    pending_deletion_bytes: int
    event_history: str
    owner_generation: int
    unresolved_corrections: int
    replicas: _containers.RepeatedCompositeFieldContainer[_storage_pb2.ReplicaStatus]
    recalls: RecallCounts
    retention: _retention_pb2.RetentionStatus
    quarantine: QuarantineWarnings
    quota: _tenant_pb2.TenantQuota
    counts_withheld: bool
    def __init__(self, tenant: _Optional[str] = ..., database_state: _Optional[_Union[_tenant_pb2.TenantState, str]] = ..., database_state_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., event_cursor: _Optional[str] = ..., counts: _Optional[_Union[TenantCounts, _Mapping]] = ..., throughput: _Optional[_Union[Throughput, _Mapping]] = ..., storages: _Optional[_Iterable[_Union[StorageStatus, _Mapping]]] = ..., receivers: _Optional[_Iterable[_Union[ReceiverStatus, _Mapping]]] = ..., incoming_limit_bytes: _Optional[int] = ..., senders: _Optional[_Iterable[_Union[SenderStatus, _Mapping]]] = ..., last_scrub: _Optional[_Union[ScrubSummary, _Mapping]] = ..., open_findings: _Optional[_Iterable[_Union[ScrubFindingCount, _Mapping]]] = ..., audit_seal: _Optional[_Union[_audit_seal_pb2.AuditSealStatus, _Mapping]] = ..., pending_deletions: _Optional[int] = ..., pending_deletion_bytes: _Optional[int] = ..., event_history: _Optional[str] = ..., owner_generation: _Optional[int] = ..., unresolved_corrections: _Optional[int] = ..., replicas: _Optional[_Iterable[_Union[_storage_pb2.ReplicaStatus, _Mapping]]] = ..., recalls: _Optional[_Union[RecallCounts, _Mapping]] = ..., retention: _Optional[_Union[_retention_pb2.RetentionStatus, _Mapping]] = ..., quarantine: _Optional[_Union[QuarantineWarnings, _Mapping]] = ..., quota: _Optional[_Union[_tenant_pb2.TenantQuota, _Mapping]] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class QuarantineWarnings(_message.Message):
    __slots__ = ("oldest_age", "held_files", "held_bytes", "age_passed", "bytes_passed")
    OLDEST_AGE_FIELD_NUMBER: _ClassVar[int]
    HELD_FILES_FIELD_NUMBER: _ClassVar[int]
    HELD_BYTES_FIELD_NUMBER: _ClassVar[int]
    AGE_PASSED_FIELD_NUMBER: _ClassVar[int]
    BYTES_PASSED_FIELD_NUMBER: _ClassVar[int]
    oldest_age: _duration_pb2.Duration
    held_files: int
    held_bytes: int
    age_passed: bool
    bytes_passed: bool
    def __init__(self, oldest_age: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., held_files: _Optional[int] = ..., held_bytes: _Optional[int] = ..., age_passed: _Optional[bool] = ..., bytes_passed: _Optional[bool] = ...) -> None: ...

class ScrubSummary(_message.Message):
    __slots__ = ("job", "state", "start_time", "end_time", "findings")
    JOB_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    FINDINGS_FIELD_NUMBER: _ClassVar[int]
    job: str
    state: _job_pb2.JobState
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    findings: _containers.RepeatedCompositeFieldContainer[ScrubFindingCount]
    def __init__(self, job: _Optional[str] = ..., state: _Optional[_Union[_job_pb2.JobState, str]] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., findings: _Optional[_Iterable[_Union[ScrubFindingCount, _Mapping]]] = ...) -> None: ...

class ScrubFindingCount(_message.Message):
    __slots__ = ("kind", "findings")
    KIND_FIELD_NUMBER: _ClassVar[int]
    FINDINGS_FIELD_NUMBER: _ClassVar[int]
    kind: _correction_pb2.ScrubFindingKind
    findings: int
    def __init__(self, kind: _Optional[_Union[_correction_pb2.ScrubFindingKind, str]] = ..., findings: _Optional[int] = ...) -> None: ...

class GetStatusRequest(_message.Message):
    __slots__ = ("scope", "page_size", "page_token")
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    scope: _scope_pb2.Scope
    page_size: int
    page_token: str
    def __init__(self, scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class GetStatusResponse(_message.Message):
    __slots__ = ("tenants", "next_page_token", "time", "expiring_keys", "installation_audit_seal")
    TENANTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRING_KEYS_FIELD_NUMBER: _ClassVar[int]
    INSTALLATION_AUDIT_SEAL_FIELD_NUMBER: _ClassVar[int]
    tenants: _containers.RepeatedCompositeFieldContainer[TenantStatus]
    next_page_token: str
    time: _timestamp_pb2.Timestamp
    expiring_keys: _containers.RepeatedCompositeFieldContainer[_access_pb2.Key]
    installation_audit_seal: _audit_seal_pb2.AuditSealStatus
    def __init__(self, tenants: _Optional[_Iterable[_Union[TenantStatus, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expiring_keys: _Optional[_Iterable[_Union[_access_pb2.Key, _Mapping]]] = ..., installation_audit_seal: _Optional[_Union[_audit_seal_pb2.AuditSealStatus, _Mapping]] = ...) -> None: ...

class AssociationFailed(_message.Message):
    __slots__ = ("receiver", "caller", "failure", "count", "hosts", "sop_classes", "port")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    FAILURE_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    HOSTS_FIELD_NUMBER: _ClassVar[int]
    SOP_CLASSES_FIELD_NUMBER: _ClassVar[int]
    PORT_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    caller: _quarantine_pb2.Caller
    failure: AssociationFailure
    count: int
    hosts: int
    sop_classes: _containers.RepeatedScalarFieldContainer[str]
    port: int
    def __init__(self, receiver: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., failure: _Optional[_Union[AssociationFailure, str]] = ..., count: _Optional[int] = ..., hosts: _Optional[int] = ..., sop_classes: _Optional[_Iterable[str]] = ..., port: _Optional[int] = ...) -> None: ...

class ReceptionStepReached(_message.Message):
    __slots__ = ("reception", "receiver", "arrival", "step", "previous_step", "counts", "patient_label", "study_label", "retry_of", "patient_id", "study_id", "series_defaced")
    RECEPTION_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    ARRIVAL_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_STEP_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    RETRY_OF_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_DEFACED_FIELD_NUMBER: _ClassVar[int]
    reception: str
    receiver: str
    arrival: int
    step: _reception_pb2.ReceptionStep
    previous_step: _reception_pb2.ReceptionStep
    counts: _reception_pb2.ReceptionCounts
    patient_label: str
    study_label: str
    retry_of: str
    patient_id: str
    study_id: str
    series_defaced: int
    def __init__(self, reception: _Optional[str] = ..., receiver: _Optional[str] = ..., arrival: _Optional[int] = ..., step: _Optional[_Union[_reception_pb2.ReceptionStep, str]] = ..., previous_step: _Optional[_Union[_reception_pb2.ReceptionStep, str]] = ..., counts: _Optional[_Union[_reception_pb2.ReceptionCounts, _Mapping]] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., retry_of: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_defaced: _Optional[int] = ...) -> None: ...

class ReceptionProgressed(_message.Message):
    __slots__ = ("reception", "receiver", "arrival", "step", "counts")
    RECEPTION_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    ARRIVAL_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    reception: str
    receiver: str
    arrival: int
    step: _reception_pb2.ReceptionStep
    counts: _reception_pb2.ReceptionCounts
    def __init__(self, reception: _Optional[str] = ..., receiver: _Optional[str] = ..., arrival: _Optional[int] = ..., step: _Optional[_Union[_reception_pb2.ReceptionStep, str]] = ..., counts: _Optional[_Union[_reception_pb2.ReceptionCounts, _Mapping]] = ...) -> None: ...

class FileQuarantined(_message.Message):
    __slots__ = ("file", "reception", "receiver", "reason", "size_bytes", "held_files", "held_bytes")
    FILE_FIELD_NUMBER: _ClassVar[int]
    RECEPTION_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    HELD_FILES_FIELD_NUMBER: _ClassVar[int]
    HELD_BYTES_FIELD_NUMBER: _ClassVar[int]
    file: str
    reception: str
    receiver: str
    reason: _quarantine_pb2.QuarantineReason
    size_bytes: int
    held_files: int
    held_bytes: int
    def __init__(self, file: _Optional[str] = ..., reception: _Optional[str] = ..., receiver: _Optional[str] = ..., reason: _Optional[_Union[_quarantine_pb2.QuarantineReason, str]] = ..., size_bytes: _Optional[int] = ..., held_files: _Optional[int] = ..., held_bytes: _Optional[int] = ...) -> None: ...

class QuarantineDecided(_message.Message):
    __slots__ = ("file", "state", "release_mode", "release_reception", "held_files", "held_bytes")
    FILE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    RELEASE_MODE_FIELD_NUMBER: _ClassVar[int]
    RELEASE_RECEPTION_FIELD_NUMBER: _ClassVar[int]
    HELD_FILES_FIELD_NUMBER: _ClassVar[int]
    HELD_BYTES_FIELD_NUMBER: _ClassVar[int]
    file: str
    state: _quarantine_pb2.QuarantineState
    release_mode: _quarantine_pb2.ReleaseMode
    release_reception: str
    held_files: int
    held_bytes: int
    def __init__(self, file: _Optional[str] = ..., state: _Optional[_Union[_quarantine_pb2.QuarantineState, str]] = ..., release_mode: _Optional[_Union[_quarantine_pb2.ReleaseMode, str]] = ..., release_reception: _Optional[str] = ..., held_files: _Optional[int] = ..., held_bytes: _Optional[int] = ...) -> None: ...

class ReceiverHealthChanged(_message.Message):
    __slots__ = ("receiver", "health")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    health: _receiver_pb2.ReceiverHealth
    def __init__(self, receiver: _Optional[str] = ..., health: _Optional[_Union[_receiver_pb2.ReceiverHealth, _Mapping]] = ...) -> None: ...

class StorageSpaceChanged(_message.Message):
    __slots__ = ("storage", "state", "used_bytes", "free_bytes", "counts_withheld")
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    USED_BYTES_FIELD_NUMBER: _ClassVar[int]
    FREE_BYTES_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    storage: str
    state: StorageSpaceState
    used_bytes: int
    free_bytes: int
    counts_withheld: bool
    def __init__(self, storage: _Optional[str] = ..., state: _Optional[_Union[StorageSpaceState, str]] = ..., used_bytes: _Optional[int] = ..., free_bytes: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class FramesAdded(_message.Message):
    __slots__ = ("patient_label", "study_label", "series_label", "instances", "series_done", "instances_done", "finished", "patient_id", "study_id", "series_id")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    SERIES_DONE_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_DONE_FIELD_NUMBER: _ClassVar[int]
    FINISHED_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    series_label: str
    instances: int
    series_done: int
    instances_done: int
    finished: bool
    patient_id: str
    study_id: str
    series_id: str
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., instances: _Optional[int] = ..., series_done: _Optional[int] = ..., instances_done: _Optional[int] = ..., finished: _Optional[bool] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_id: _Optional[str] = ...) -> None: ...

class JobStepReached(_message.Message):
    __slots__ = ("job", "state", "previous_state", "counts", "sender", "receiver", "reception", "retry_of", "reason")
    JOB_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_STATE_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    RECEPTION_FIELD_NUMBER: _ClassVar[int]
    RETRY_OF_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    job: str
    state: _job_pb2.JobState
    previous_state: _job_pb2.JobState
    counts: _job_pb2.JobCounts
    sender: str
    receiver: str
    reception: str
    retry_of: str
    reason: str
    def __init__(self, job: _Optional[str] = ..., state: _Optional[_Union[_job_pb2.JobState, str]] = ..., previous_state: _Optional[_Union[_job_pb2.JobState, str]] = ..., counts: _Optional[_Union[_job_pb2.JobCounts, _Mapping]] = ..., sender: _Optional[str] = ..., receiver: _Optional[str] = ..., reception: _Optional[str] = ..., retry_of: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class JobProgressed(_message.Message):
    __slots__ = ("job", "counts", "sender")
    JOB_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    job: str
    counts: _job_pb2.JobCounts
    sender: str
    def __init__(self, job: _Optional[str] = ..., counts: _Optional[_Union[_job_pb2.JobCounts, _Mapping]] = ..., sender: _Optional[str] = ...) -> None: ...

class SenderHealthChanged(_message.Message):
    __slots__ = ("sender", "health")
    SENDER_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    sender: str
    health: _sender_pb2.SenderHealth
    def __init__(self, sender: _Optional[str] = ..., health: _Optional[_Union[_sender_pb2.SenderHealth, _Mapping]] = ...) -> None: ...

class ScrubFindingChanged(_message.Message):
    __slots__ = ("finding", "kind", "storage", "patient_label", "study_label", "series_label", "cleared", "job", "patient_id", "study_id", "series_id")
    FINDING_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    CLEARED_FIELD_NUMBER: _ClassVar[int]
    JOB_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    finding: str
    kind: _correction_pb2.ScrubFindingKind
    storage: str
    patient_label: str
    study_label: str
    series_label: str
    cleared: bool
    job: str
    patient_id: str
    study_id: str
    series_id: str
    def __init__(self, finding: _Optional[str] = ..., kind: _Optional[_Union[_correction_pb2.ScrubFindingKind, str]] = ..., storage: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., cleared: _Optional[bool] = ..., job: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_id: _Optional[str] = ...) -> None: ...

class CatalogChanged(_message.Message):
    __slots__ = ("correction", "kind", "state", "patient_label", "study_label", "series_label", "to_label", "instances", "revision", "origin", "patient_id", "study_id", "series_id")
    CORRECTION_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    TO_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    REVISION_FIELD_NUMBER: _ClassVar[int]
    ORIGIN_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    correction: str
    kind: _correction_pb2.CorrectionKind
    state: _correction_pb2.CorrectionState
    patient_label: str
    study_label: str
    series_label: str
    to_label: str
    instances: int
    revision: int
    origin: _correction_pb2.CorrectionOrigin
    patient_id: str
    study_id: str
    series_id: str
    def __init__(self, correction: _Optional[str] = ..., kind: _Optional[_Union[_correction_pb2.CorrectionKind, str]] = ..., state: _Optional[_Union[_correction_pb2.CorrectionState, str]] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., to_label: _Optional[str] = ..., instances: _Optional[int] = ..., revision: _Optional[int] = ..., origin: _Optional[_Union[_correction_pb2.CorrectionOrigin, str]] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_id: _Optional[str] = ...) -> None: ...

class ReplicaBehind(_message.Message):
    __slots__ = ("replica", "primary", "lag", "series_behind", "recovered", "counts_withheld")
    REPLICA_FIELD_NUMBER: _ClassVar[int]
    PRIMARY_FIELD_NUMBER: _ClassVar[int]
    LAG_FIELD_NUMBER: _ClassVar[int]
    SERIES_BEHIND_FIELD_NUMBER: _ClassVar[int]
    RECOVERED_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    replica: str
    primary: str
    lag: _duration_pb2.Duration
    series_behind: int
    recovered: bool
    counts_withheld: bool
    def __init__(self, replica: _Optional[str] = ..., primary: _Optional[str] = ..., lag: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., series_behind: _Optional[int] = ..., recovered: _Optional[bool] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class StorageSwitched(_message.Message):
    __slots__ = ("primary", "replica", "series_drained", "associations_refused", "pause", "refused", "refusal", "switch_generation", "counts_withheld")
    PRIMARY_FIELD_NUMBER: _ClassVar[int]
    REPLICA_FIELD_NUMBER: _ClassVar[int]
    SERIES_DRAINED_FIELD_NUMBER: _ClassVar[int]
    ASSOCIATIONS_REFUSED_FIELD_NUMBER: _ClassVar[int]
    PAUSE_FIELD_NUMBER: _ClassVar[int]
    REFUSED_FIELD_NUMBER: _ClassVar[int]
    REFUSAL_FIELD_NUMBER: _ClassVar[int]
    SWITCH_GENERATION_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    primary: str
    replica: str
    series_drained: int
    associations_refused: int
    pause: _duration_pb2.Duration
    refused: bool
    refusal: str
    switch_generation: int
    counts_withheld: bool
    def __init__(self, primary: _Optional[str] = ..., replica: _Optional[str] = ..., series_drained: _Optional[int] = ..., associations_refused: _Optional[int] = ..., pause: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., refused: _Optional[bool] = ..., refusal: _Optional[str] = ..., switch_generation: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class HoldChanged(_message.Message):
    __slots__ = ("hold", "state", "patient_label", "study_label", "series_label", "whole_tenant", "found_on_storage")
    HOLD_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    WHOLE_TENANT_FIELD_NUMBER: _ClassVar[int]
    FOUND_ON_STORAGE_FIELD_NUMBER: _ClassVar[int]
    hold: str
    state: _retention_pb2.HoldState
    patient_label: str
    study_label: str
    series_label: str
    whole_tenant: bool
    found_on_storage: bool
    def __init__(self, hold: _Optional[str] = ..., state: _Optional[_Union[_retention_pb2.HoldState, str]] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., whole_tenant: _Optional[bool] = ..., found_on_storage: _Optional[bool] = ...) -> None: ...

class RetentionClock(_message.Message):
    __slots__ = ("paused", "clock_step", "last_pass_time")
    PAUSED_FIELD_NUMBER: _ClassVar[int]
    CLOCK_STEP_FIELD_NUMBER: _ClassVar[int]
    LAST_PASS_TIME_FIELD_NUMBER: _ClassVar[int]
    paused: bool
    clock_step: _duration_pb2.Duration
    last_pass_time: _timestamp_pb2.Timestamp
    def __init__(self, paused: _Optional[bool] = ..., clock_step: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., last_pass_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class FilesDropped(_message.Message):
    __slots__ = ("receiver", "rule_set", "rule", "reason", "files", "bytes", "studies")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    RULE_SET_FIELD_NUMBER: _ClassVar[int]
    RULE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    rule_set: int
    rule: str
    reason: str
    files: int
    bytes: int
    studies: int
    def __init__(self, receiver: _Optional[str] = ..., rule_set: _Optional[int] = ..., rule: _Optional[str] = ..., reason: _Optional[str] = ..., files: _Optional[int] = ..., bytes: _Optional[int] = ..., studies: _Optional[int] = ...) -> None: ...

class RetentionDue(_message.Message):
    __slots__ = ("patient_label", "study_label", "rule", "patient_id", "study_id")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    RULE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    rule: str
    patient_id: str
    study_id: str
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., rule: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ...) -> None: ...

class TopicsChanged(_message.Message):
    __slots__ = ("level", "patient_label", "study_label", "series_label", "patient_id", "study_id", "series_id", "added", "removed")
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    level: _topic_pb2.TopicLevel
    patient_label: str
    study_label: str
    series_label: str
    patient_id: str
    study_id: str
    series_id: str
    added: _containers.RepeatedScalarFieldContainer[str]
    removed: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, level: _Optional[_Union[_topic_pb2.TopicLevel, str]] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_id: _Optional[str] = ..., added: _Optional[_Iterable[str]] = ..., removed: _Optional[_Iterable[str]] = ...) -> None: ...

class QuarantineAging(_message.Message):
    __slots__ = ("oldest_age", "held_files", "held_bytes", "age_passed", "bytes_passed", "recovered")
    OLDEST_AGE_FIELD_NUMBER: _ClassVar[int]
    HELD_FILES_FIELD_NUMBER: _ClassVar[int]
    HELD_BYTES_FIELD_NUMBER: _ClassVar[int]
    AGE_PASSED_FIELD_NUMBER: _ClassVar[int]
    BYTES_PASSED_FIELD_NUMBER: _ClassVar[int]
    RECOVERED_FIELD_NUMBER: _ClassVar[int]
    oldest_age: _duration_pb2.Duration
    held_files: int
    held_bytes: int
    age_passed: bool
    bytes_passed: bool
    recovered: bool
    def __init__(self, oldest_age: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., held_files: _Optional[int] = ..., held_bytes: _Optional[int] = ..., age_passed: _Optional[bool] = ..., bytes_passed: _Optional[bool] = ..., recovered: _Optional[bool] = ...) -> None: ...

class SenderAllowIdentifiedChanged(_message.Message):
    __slots__ = ("sender", "allow_identified")
    SENDER_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFIED_FIELD_NUMBER: _ClassVar[int]
    sender: str
    allow_identified: bool
    def __init__(self, sender: _Optional[str] = ..., allow_identified: _Optional[bool] = ...) -> None: ...

class StudyMoved(_message.Message):
    __slots__ = ("correction", "state", "from_patient_label", "to_patient_label", "study_label", "series", "instances", "from_patient_id", "to_patient_id", "study_id")
    CORRECTION_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    FROM_PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    TO_PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    FROM_PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    TO_PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    correction: str
    state: _correction_pb2.CorrectionState
    from_patient_label: str
    to_patient_label: str
    study_label: str
    series: int
    instances: int
    from_patient_id: str
    to_patient_id: str
    study_id: str
    def __init__(self, correction: _Optional[str] = ..., state: _Optional[_Union[_correction_pb2.CorrectionState, str]] = ..., from_patient_label: _Optional[str] = ..., to_patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series: _Optional[int] = ..., instances: _Optional[int] = ..., from_patient_id: _Optional[str] = ..., to_patient_id: _Optional[str] = ..., study_id: _Optional[str] = ...) -> None: ...

class PatientMerged(_message.Message):
    __slots__ = ("correction", "state", "from_patient_label", "to_patient_label", "studies", "series", "instances", "from_patient_id", "to_patient_id")
    CORRECTION_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    FROM_PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    TO_PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    FROM_PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    TO_PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    correction: str
    state: _correction_pb2.CorrectionState
    from_patient_label: str
    to_patient_label: str
    studies: int
    series: int
    instances: int
    from_patient_id: str
    to_patient_id: str
    def __init__(self, correction: _Optional[str] = ..., state: _Optional[_Union[_correction_pb2.CorrectionState, str]] = ..., from_patient_label: _Optional[str] = ..., to_patient_label: _Optional[str] = ..., studies: _Optional[int] = ..., series: _Optional[int] = ..., instances: _Optional[int] = ..., from_patient_id: _Optional[str] = ..., to_patient_id: _Optional[str] = ...) -> None: ...

class StudySettled(_message.Message):
    __slots__ = ("reception", "receiver", "arrival", "first_arrival", "patient_label", "study_label", "end", "counts", "summary", "retry_of", "patient_id", "study_id")
    RECEPTION_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    ARRIVAL_FIELD_NUMBER: _ClassVar[int]
    FIRST_ARRIVAL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    RETRY_OF_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    reception: str
    receiver: str
    arrival: int
    first_arrival: bool
    patient_label: str
    study_label: str
    end: _reception_pb2.ReceptionStep
    counts: _reception_pb2.ReceptionCounts
    summary: _reception_pb2.IngestSummary
    retry_of: str
    patient_id: str
    study_id: str
    def __init__(self, reception: _Optional[str] = ..., receiver: _Optional[str] = ..., arrival: _Optional[int] = ..., first_arrival: _Optional[bool] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., end: _Optional[_Union[_reception_pb2.ReceptionStep, str]] = ..., counts: _Optional[_Union[_reception_pb2.ReceptionCounts, _Mapping]] = ..., summary: _Optional[_Union[_reception_pb2.IngestSummary, _Mapping]] = ..., retry_of: _Optional[str] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ...) -> None: ...

class QuotaChanged(_message.Message):
    __slots__ = ("state", "used_bytes", "used_instances", "bytes_bound", "instances_bound", "counts_withheld")
    STATE_FIELD_NUMBER: _ClassVar[int]
    USED_BYTES_FIELD_NUMBER: _ClassVar[int]
    USED_INSTANCES_FIELD_NUMBER: _ClassVar[int]
    BYTES_BOUND_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_BOUND_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    state: _tenant_pb2.QuotaState
    used_bytes: int
    used_instances: int
    bytes_bound: int
    instances_bound: int
    counts_withheld: bool
    def __init__(self, state: _Optional[_Union[_tenant_pb2.QuotaState, str]] = ..., used_bytes: _Optional[int] = ..., used_instances: _Optional[int] = ..., bytes_bound: _Optional[int] = ..., instances_bound: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class CatalogRebuilt(_message.Message):
    __slots__ = ("job", "instances", "new_history", "counts_withheld")
    JOB_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    NEW_HISTORY_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    job: str
    instances: int
    new_history: bool
    counts_withheld: bool
    def __init__(self, job: _Optional[str] = ..., instances: _Optional[int] = ..., new_history: _Optional[bool] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class Event(_message.Message):
    __slots__ = ("cursor", "time", "tenant", "type", "association_failed", "reception_step", "file_quarantined", "quarantine_decided", "receiver_health", "storage_space", "frames_added", "job_step", "job_progress", "sender_health", "scrub_finding", "catalog_changed", "catalog_rebuilt", "replica_behind", "storage_switched", "hold_changed", "retention_clock", "quarantine_aging", "sender_allow_identified", "quota", "study_moved", "patient_merged", "study_settled", "webhook_health", "qr_refused", "commitment_requested", "commitment_answered", "commitment_refused", "worklist_step_created", "worklist_step_updated", "worklist_step_canceled", "worklist_step_removed", "worklist_refused", "mpps_in_progress", "mpps_completed", "mpps_discontinued", "study_completed", "retention_due", "key_changed", "grant_changed", "tenant_changed", "config_changed", "mpps_expired", "reception_progress", "topics_changed", "rejection_received", "rejection_applied", "rejection_ignored", "rejection_withdrawn", "rejection_expired", "download_ready", "download_expired", "download_revoked", "download_gone", "study_link_made", "study_link_revoked", "study_link_expired", "backup_ended", "study_prepared", "prepared_changed", "study_filled", "prepared_expired", "prepared_removed", "files_dropped")
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    ASSOCIATION_FAILED_FIELD_NUMBER: _ClassVar[int]
    RECEPTION_STEP_FIELD_NUMBER: _ClassVar[int]
    FILE_QUARANTINED_FIELD_NUMBER: _ClassVar[int]
    QUARANTINE_DECIDED_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_HEALTH_FIELD_NUMBER: _ClassVar[int]
    STORAGE_SPACE_FIELD_NUMBER: _ClassVar[int]
    FRAMES_ADDED_FIELD_NUMBER: _ClassVar[int]
    JOB_STEP_FIELD_NUMBER: _ClassVar[int]
    JOB_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    SENDER_HEALTH_FIELD_NUMBER: _ClassVar[int]
    SCRUB_FINDING_FIELD_NUMBER: _ClassVar[int]
    CATALOG_CHANGED_FIELD_NUMBER: _ClassVar[int]
    CATALOG_REBUILT_FIELD_NUMBER: _ClassVar[int]
    REPLICA_BEHIND_FIELD_NUMBER: _ClassVar[int]
    STORAGE_SWITCHED_FIELD_NUMBER: _ClassVar[int]
    HOLD_CHANGED_FIELD_NUMBER: _ClassVar[int]
    RETENTION_CLOCK_FIELD_NUMBER: _ClassVar[int]
    QUARANTINE_AGING_FIELD_NUMBER: _ClassVar[int]
    SENDER_ALLOW_IDENTIFIED_FIELD_NUMBER: _ClassVar[int]
    QUOTA_FIELD_NUMBER: _ClassVar[int]
    STUDY_MOVED_FIELD_NUMBER: _ClassVar[int]
    PATIENT_MERGED_FIELD_NUMBER: _ClassVar[int]
    STUDY_SETTLED_FIELD_NUMBER: _ClassVar[int]
    WEBHOOK_HEALTH_FIELD_NUMBER: _ClassVar[int]
    QR_REFUSED_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_REQUESTED_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_ANSWERED_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_REFUSED_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_STEP_CREATED_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_STEP_UPDATED_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_STEP_CANCELED_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_STEP_REMOVED_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_REFUSED_FIELD_NUMBER: _ClassVar[int]
    MPPS_IN_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    MPPS_COMPLETED_FIELD_NUMBER: _ClassVar[int]
    MPPS_DISCONTINUED_FIELD_NUMBER: _ClassVar[int]
    STUDY_COMPLETED_FIELD_NUMBER: _ClassVar[int]
    RETENTION_DUE_FIELD_NUMBER: _ClassVar[int]
    KEY_CHANGED_FIELD_NUMBER: _ClassVar[int]
    GRANT_CHANGED_FIELD_NUMBER: _ClassVar[int]
    TENANT_CHANGED_FIELD_NUMBER: _ClassVar[int]
    CONFIG_CHANGED_FIELD_NUMBER: _ClassVar[int]
    MPPS_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    RECEPTION_PROGRESS_FIELD_NUMBER: _ClassVar[int]
    TOPICS_CHANGED_FIELD_NUMBER: _ClassVar[int]
    REJECTION_RECEIVED_FIELD_NUMBER: _ClassVar[int]
    REJECTION_APPLIED_FIELD_NUMBER: _ClassVar[int]
    REJECTION_IGNORED_FIELD_NUMBER: _ClassVar[int]
    REJECTION_WITHDRAWN_FIELD_NUMBER: _ClassVar[int]
    REJECTION_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    DOWNLOAD_READY_FIELD_NUMBER: _ClassVar[int]
    DOWNLOAD_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    DOWNLOAD_REVOKED_FIELD_NUMBER: _ClassVar[int]
    DOWNLOAD_GONE_FIELD_NUMBER: _ClassVar[int]
    STUDY_LINK_MADE_FIELD_NUMBER: _ClassVar[int]
    STUDY_LINK_REVOKED_FIELD_NUMBER: _ClassVar[int]
    STUDY_LINK_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    BACKUP_ENDED_FIELD_NUMBER: _ClassVar[int]
    STUDY_PREPARED_FIELD_NUMBER: _ClassVar[int]
    PREPARED_CHANGED_FIELD_NUMBER: _ClassVar[int]
    STUDY_FILLED_FIELD_NUMBER: _ClassVar[int]
    PREPARED_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    PREPARED_REMOVED_FIELD_NUMBER: _ClassVar[int]
    FILES_DROPPED_FIELD_NUMBER: _ClassVar[int]
    cursor: str
    time: _timestamp_pb2.Timestamp
    tenant: str
    type: EventType
    association_failed: AssociationFailed
    reception_step: ReceptionStepReached
    file_quarantined: FileQuarantined
    quarantine_decided: QuarantineDecided
    receiver_health: ReceiverHealthChanged
    storage_space: StorageSpaceChanged
    frames_added: FramesAdded
    job_step: JobStepReached
    job_progress: JobProgressed
    sender_health: SenderHealthChanged
    scrub_finding: ScrubFindingChanged
    catalog_changed: CatalogChanged
    catalog_rebuilt: CatalogRebuilt
    replica_behind: ReplicaBehind
    storage_switched: StorageSwitched
    hold_changed: HoldChanged
    retention_clock: RetentionClock
    quarantine_aging: QuarantineAging
    sender_allow_identified: SenderAllowIdentifiedChanged
    quota: QuotaChanged
    study_moved: StudyMoved
    patient_merged: PatientMerged
    study_settled: StudySettled
    webhook_health: WebhookHealthChanged
    qr_refused: QrRefused
    commitment_requested: CommitmentRequested
    commitment_answered: CommitmentAnswered
    commitment_refused: CommitmentRefused
    worklist_step_created: WorklistStepChanged
    worklist_step_updated: WorklistStepChanged
    worklist_step_canceled: WorklistStepChanged
    worklist_step_removed: WorklistStepRemoved
    worklist_refused: WorklistRefused
    mpps_in_progress: MppsChanged
    mpps_completed: MppsChanged
    mpps_discontinued: MppsChanged
    study_completed: StudyCompleted
    retention_due: RetentionDue
    key_changed: KeyChanged
    grant_changed: GrantChanged
    tenant_changed: TenantChanged
    config_changed: ConfigChanged
    mpps_expired: MppsChanged
    reception_progress: ReceptionProgressed
    topics_changed: TopicsChanged
    rejection_received: _rejection_pb2.RejectionChanged
    rejection_applied: _rejection_pb2.RejectionChanged
    rejection_ignored: _rejection_pb2.RejectionChanged
    rejection_withdrawn: _rejection_pb2.RejectionChanged
    rejection_expired: _rejection_pb2.RejectionChanged
    download_ready: _download_pb2.DownloadChanged
    download_expired: _download_pb2.DownloadChanged
    download_revoked: _download_pb2.DownloadChanged
    download_gone: _download_pb2.DownloadChanged
    study_link_made: _study_link_pb2.StudyLinkChanged
    study_link_revoked: _study_link_pb2.StudyLinkChanged
    study_link_expired: _study_link_pb2.StudyLinkChanged
    backup_ended: BackupEnded
    study_prepared: _prepared_pb2.PreparedRecordChanged
    prepared_changed: _prepared_pb2.PreparedRecordChanged
    study_filled: _prepared_pb2.PreparedRecordChanged
    prepared_expired: _prepared_pb2.PreparedRecordChanged
    prepared_removed: _prepared_pb2.PreparedRecordChanged
    files_dropped: FilesDropped
    def __init__(self, cursor: _Optional[str] = ..., time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., tenant: _Optional[str] = ..., type: _Optional[_Union[EventType, str]] = ..., association_failed: _Optional[_Union[AssociationFailed, _Mapping]] = ..., reception_step: _Optional[_Union[ReceptionStepReached, _Mapping]] = ..., file_quarantined: _Optional[_Union[FileQuarantined, _Mapping]] = ..., quarantine_decided: _Optional[_Union[QuarantineDecided, _Mapping]] = ..., receiver_health: _Optional[_Union[ReceiverHealthChanged, _Mapping]] = ..., storage_space: _Optional[_Union[StorageSpaceChanged, _Mapping]] = ..., frames_added: _Optional[_Union[FramesAdded, _Mapping]] = ..., job_step: _Optional[_Union[JobStepReached, _Mapping]] = ..., job_progress: _Optional[_Union[JobProgressed, _Mapping]] = ..., sender_health: _Optional[_Union[SenderHealthChanged, _Mapping]] = ..., scrub_finding: _Optional[_Union[ScrubFindingChanged, _Mapping]] = ..., catalog_changed: _Optional[_Union[CatalogChanged, _Mapping]] = ..., catalog_rebuilt: _Optional[_Union[CatalogRebuilt, _Mapping]] = ..., replica_behind: _Optional[_Union[ReplicaBehind, _Mapping]] = ..., storage_switched: _Optional[_Union[StorageSwitched, _Mapping]] = ..., hold_changed: _Optional[_Union[HoldChanged, _Mapping]] = ..., retention_clock: _Optional[_Union[RetentionClock, _Mapping]] = ..., quarantine_aging: _Optional[_Union[QuarantineAging, _Mapping]] = ..., sender_allow_identified: _Optional[_Union[SenderAllowIdentifiedChanged, _Mapping]] = ..., quota: _Optional[_Union[QuotaChanged, _Mapping]] = ..., study_moved: _Optional[_Union[StudyMoved, _Mapping]] = ..., patient_merged: _Optional[_Union[PatientMerged, _Mapping]] = ..., study_settled: _Optional[_Union[StudySettled, _Mapping]] = ..., webhook_health: _Optional[_Union[WebhookHealthChanged, _Mapping]] = ..., qr_refused: _Optional[_Union[QrRefused, _Mapping]] = ..., commitment_requested: _Optional[_Union[CommitmentRequested, _Mapping]] = ..., commitment_answered: _Optional[_Union[CommitmentAnswered, _Mapping]] = ..., commitment_refused: _Optional[_Union[CommitmentRefused, _Mapping]] = ..., worklist_step_created: _Optional[_Union[WorklistStepChanged, _Mapping]] = ..., worklist_step_updated: _Optional[_Union[WorklistStepChanged, _Mapping]] = ..., worklist_step_canceled: _Optional[_Union[WorklistStepChanged, _Mapping]] = ..., worklist_step_removed: _Optional[_Union[WorklistStepRemoved, _Mapping]] = ..., worklist_refused: _Optional[_Union[WorklistRefused, _Mapping]] = ..., mpps_in_progress: _Optional[_Union[MppsChanged, _Mapping]] = ..., mpps_completed: _Optional[_Union[MppsChanged, _Mapping]] = ..., mpps_discontinued: _Optional[_Union[MppsChanged, _Mapping]] = ..., study_completed: _Optional[_Union[StudyCompleted, _Mapping]] = ..., retention_due: _Optional[_Union[RetentionDue, _Mapping]] = ..., key_changed: _Optional[_Union[KeyChanged, _Mapping]] = ..., grant_changed: _Optional[_Union[GrantChanged, _Mapping]] = ..., tenant_changed: _Optional[_Union[TenantChanged, _Mapping]] = ..., config_changed: _Optional[_Union[ConfigChanged, _Mapping]] = ..., mpps_expired: _Optional[_Union[MppsChanged, _Mapping]] = ..., reception_progress: _Optional[_Union[ReceptionProgressed, _Mapping]] = ..., topics_changed: _Optional[_Union[TopicsChanged, _Mapping]] = ..., rejection_received: _Optional[_Union[_rejection_pb2.RejectionChanged, _Mapping]] = ..., rejection_applied: _Optional[_Union[_rejection_pb2.RejectionChanged, _Mapping]] = ..., rejection_ignored: _Optional[_Union[_rejection_pb2.RejectionChanged, _Mapping]] = ..., rejection_withdrawn: _Optional[_Union[_rejection_pb2.RejectionChanged, _Mapping]] = ..., rejection_expired: _Optional[_Union[_rejection_pb2.RejectionChanged, _Mapping]] = ..., download_ready: _Optional[_Union[_download_pb2.DownloadChanged, _Mapping]] = ..., download_expired: _Optional[_Union[_download_pb2.DownloadChanged, _Mapping]] = ..., download_revoked: _Optional[_Union[_download_pb2.DownloadChanged, _Mapping]] = ..., download_gone: _Optional[_Union[_download_pb2.DownloadChanged, _Mapping]] = ..., study_link_made: _Optional[_Union[_study_link_pb2.StudyLinkChanged, _Mapping]] = ..., study_link_revoked: _Optional[_Union[_study_link_pb2.StudyLinkChanged, _Mapping]] = ..., study_link_expired: _Optional[_Union[_study_link_pb2.StudyLinkChanged, _Mapping]] = ..., backup_ended: _Optional[_Union[BackupEnded, _Mapping]] = ..., study_prepared: _Optional[_Union[_prepared_pb2.PreparedRecordChanged, _Mapping]] = ..., prepared_changed: _Optional[_Union[_prepared_pb2.PreparedRecordChanged, _Mapping]] = ..., study_filled: _Optional[_Union[_prepared_pb2.PreparedRecordChanged, _Mapping]] = ..., prepared_expired: _Optional[_Union[_prepared_pb2.PreparedRecordChanged, _Mapping]] = ..., prepared_removed: _Optional[_Union[_prepared_pb2.PreparedRecordChanged, _Mapping]] = ..., files_dropped: _Optional[_Union[FilesDropped, _Mapping]] = ...) -> None: ...

class KeyChanged(_message.Message):
    __slots__ = ("key", "change", "successor", "until", "actor_key", "audit_entry", "tenant", "role", "masked")
    KEY_FIELD_NUMBER: _ClassVar[int]
    CHANGE_FIELD_NUMBER: _ClassVar[int]
    SUCCESSOR_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    ACTOR_KEY_FIELD_NUMBER: _ClassVar[int]
    AUDIT_ENTRY_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    MASKED_FIELD_NUMBER: _ClassVar[int]
    key: str
    change: KeyChange
    successor: str
    until: _timestamp_pb2.Timestamp
    actor_key: str
    audit_entry: str
    tenant: str
    role: _access_pb2.Role
    masked: bool
    def __init__(self, key: _Optional[str] = ..., change: _Optional[_Union[KeyChange, str]] = ..., successor: _Optional[str] = ..., until: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., actor_key: _Optional[str] = ..., audit_entry: _Optional[str] = ..., tenant: _Optional[str] = ..., role: _Optional[_Union[_access_pb2.Role, str]] = ..., masked: _Optional[bool] = ...) -> None: ...

class GrantChanged(_message.Message):
    __slots__ = ("key", "tenant", "tenant_id", "change", "role", "previous_role", "actor_key", "audit_entry")
    KEY_FIELD_NUMBER: _ClassVar[int]
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    CHANGE_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_ROLE_FIELD_NUMBER: _ClassVar[int]
    ACTOR_KEY_FIELD_NUMBER: _ClassVar[int]
    AUDIT_ENTRY_FIELD_NUMBER: _ClassVar[int]
    key: str
    tenant: str
    tenant_id: str
    change: GrantChange
    role: _access_pb2.Role
    previous_role: _access_pb2.Role
    actor_key: str
    audit_entry: str
    def __init__(self, key: _Optional[str] = ..., tenant: _Optional[str] = ..., tenant_id: _Optional[str] = ..., change: _Optional[_Union[GrantChange, str]] = ..., role: _Optional[_Union[_access_pb2.Role, str]] = ..., previous_role: _Optional[_Union[_access_pb2.Role, str]] = ..., actor_key: _Optional[str] = ..., audit_entry: _Optional[str] = ...) -> None: ...

class TenantChanged(_message.Message):
    __slots__ = ("tenant", "tenant_id", "change", "state", "previous_state", "actor_key", "audit_entry")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    CHANGE_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PREVIOUS_STATE_FIELD_NUMBER: _ClassVar[int]
    ACTOR_KEY_FIELD_NUMBER: _ClassVar[int]
    AUDIT_ENTRY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    tenant_id: str
    change: TenantChange
    state: _tenant_pb2.TenantState
    previous_state: _tenant_pb2.TenantState
    actor_key: str
    audit_entry: str
    def __init__(self, tenant: _Optional[str] = ..., tenant_id: _Optional[str] = ..., change: _Optional[_Union[TenantChange, str]] = ..., state: _Optional[_Union[_tenant_pb2.TenantState, str]] = ..., previous_state: _Optional[_Union[_tenant_pb2.TenantState, str]] = ..., actor_key: _Optional[str] = ..., audit_entry: _Optional[str] = ...) -> None: ...

class BackupEnded(_message.Message):
    __slots__ = ("run", "state", "start_time", "end_time", "size_bytes", "reason")
    RUN_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    SIZE_BYTES_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    run: str
    state: _backup_pb2.BackupRunState
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    size_bytes: int
    reason: str
    def __init__(self, run: _Optional[str] = ..., state: _Optional[_Union[_backup_pb2.BackupRunState, str]] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., size_bytes: _Optional[int] = ..., reason: _Optional[str] = ...) -> None: ...

class ConfigChanged(_message.Message):
    __slots__ = ("kind", "name", "change", "fields", "actor_key", "audit_entry")
    KIND_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    CHANGE_FIELD_NUMBER: _ClassVar[int]
    FIELDS_FIELD_NUMBER: _ClassVar[int]
    ACTOR_KEY_FIELD_NUMBER: _ClassVar[int]
    AUDIT_ENTRY_FIELD_NUMBER: _ClassVar[int]
    kind: ConfigKind
    name: str
    change: ConfigChange
    fields: _containers.RepeatedScalarFieldContainer[str]
    actor_key: str
    audit_entry: str
    def __init__(self, kind: _Optional[_Union[ConfigKind, str]] = ..., name: _Optional[str] = ..., change: _Optional[_Union[ConfigChange, str]] = ..., fields: _Optional[_Iterable[str]] = ..., actor_key: _Optional[str] = ..., audit_entry: _Optional[str] = ...) -> None: ...

class WebhookHealthChanged(_message.Message):
    __slots__ = ("webhook", "state", "reason", "last_code", "consecutive_failures")
    WEBHOOK_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    LAST_CODE_FIELD_NUMBER: _ClassVar[int]
    CONSECUTIVE_FAILURES_FIELD_NUMBER: _ClassVar[int]
    webhook: str
    state: WebhookState
    reason: WebhookReason
    last_code: int
    consecutive_failures: int
    def __init__(self, webhook: _Optional[str] = ..., state: _Optional[_Union[WebhookState, str]] = ..., reason: _Optional[_Union[WebhookReason, str]] = ..., last_code: _Optional[int] = ..., consecutive_failures: _Optional[int] = ...) -> None: ...

class QrRefused(_message.Message):
    __slots__ = ("receiver", "caller", "operation", "refusal", "count")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    OPERATION_FIELD_NUMBER: _ClassVar[int]
    REFUSAL_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    caller: _quarantine_pb2.Caller
    operation: QrOperation
    refusal: QrRefusal
    count: int
    def __init__(self, receiver: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., operation: _Optional[_Union[QrOperation, str]] = ..., refusal: _Optional[_Union[QrRefusal, str]] = ..., count: _Optional[int] = ...) -> None: ...

class CommitmentRequested(_message.Message):
    __slots__ = ("receiver", "commitment", "caller", "instances", "sender", "counts_withheld")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    commitment: str
    caller: _quarantine_pb2.Caller
    instances: int
    sender: str
    counts_withheld: bool
    def __init__(self, receiver: _Optional[str] = ..., commitment: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., instances: _Optional[int] = ..., sender: _Optional[str] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class CommitmentAnswered(_message.Message):
    __slots__ = ("receiver", "commitment", "outcome", "on_association", "sender", "committed", "failed", "counts_withheld")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    ON_ASSOCIATION_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    COMMITTED_FIELD_NUMBER: _ClassVar[int]
    FAILED_FIELD_NUMBER: _ClassVar[int]
    COUNTS_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    commitment: str
    outcome: CommitmentOutcome
    on_association: bool
    sender: str
    committed: int
    failed: int
    counts_withheld: bool
    def __init__(self, receiver: _Optional[str] = ..., commitment: _Optional[str] = ..., outcome: _Optional[_Union[CommitmentOutcome, str]] = ..., on_association: _Optional[bool] = ..., sender: _Optional[str] = ..., committed: _Optional[int] = ..., failed: _Optional[int] = ..., counts_withheld: _Optional[bool] = ...) -> None: ...

class CommitmentRefused(_message.Message):
    __slots__ = ("receiver", "caller", "refusal")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    REFUSAL_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    caller: _quarantine_pb2.Caller
    refusal: CommitmentRefusal
    def __init__(self, receiver: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., refusal: _Optional[_Union[CommitmentRefusal, str]] = ...) -> None: ...

class WorklistStepChanged(_message.Message):
    __slots__ = ("step", "status", "modality", "stations")
    STEP_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    STATIONS_FIELD_NUMBER: _ClassVar[int]
    step: str
    status: _worklist_pb2.WorklistStepStatus
    modality: str
    stations: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, step: _Optional[str] = ..., status: _Optional[_Union[_worklist_pb2.WorklistStepStatus, str]] = ..., modality: _Optional[str] = ..., stations: _Optional[_Iterable[str]] = ...) -> None: ...

class WorklistStepRemoved(_message.Message):
    __slots__ = ("step", "status", "reason")
    STEP_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    step: str
    status: _worklist_pb2.WorklistStepStatus
    reason: WorklistRemoval
    def __init__(self, step: _Optional[str] = ..., status: _Optional[_Union[_worklist_pb2.WorklistStepStatus, str]] = ..., reason: _Optional[_Union[WorklistRemoval, str]] = ...) -> None: ...

class WorklistRefused(_message.Message):
    __slots__ = ("receiver", "caller", "operation", "refusal", "count")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    OPERATION_FIELD_NUMBER: _ClassVar[int]
    REFUSAL_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    caller: _quarantine_pb2.Caller
    operation: WorklistOperation
    refusal: WorklistRefusal
    count: int
    def __init__(self, receiver: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., operation: _Optional[_Union[WorklistOperation, str]] = ..., refusal: _Optional[_Union[WorklistRefusal, str]] = ..., count: _Optional[int] = ...) -> None: ...

class MppsChanged(_message.Message):
    __slots__ = ("receiver", "mpps", "caller", "modality", "step", "patient_label", "study_label", "instances", "series", "reason_code", "incorrect_worklist_entry", "patient_id", "study_id")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    MPPS_FIELD_NUMBER: _ClassVar[int]
    CALLER_FIELD_NUMBER: _ClassVar[int]
    MODALITY_FIELD_NUMBER: _ClassVar[int]
    STEP_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    INSTANCES_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    REASON_CODE_FIELD_NUMBER: _ClassVar[int]
    INCORRECT_WORKLIST_ENTRY_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    mpps: str
    caller: _quarantine_pb2.Caller
    modality: str
    step: str
    patient_label: str
    study_label: str
    instances: int
    series: int
    reason_code: str
    incorrect_worklist_entry: bool
    patient_id: str
    study_id: str
    def __init__(self, receiver: _Optional[str] = ..., mpps: _Optional[str] = ..., caller: _Optional[_Union[_quarantine_pb2.Caller, _Mapping]] = ..., modality: _Optional[str] = ..., step: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., instances: _Optional[int] = ..., series: _Optional[int] = ..., reason_code: _Optional[str] = ..., incorrect_worklist_entry: _Optional[bool] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ...) -> None: ...

class StudyCompleted(_message.Message):
    __slots__ = ("receiver", "mpps", "patient_label", "study_label", "expected", "archived", "quarantined", "missing", "patient_id", "study_id", "dropped")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    MPPS_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    EXPECTED_FIELD_NUMBER: _ClassVar[int]
    ARCHIVED_FIELD_NUMBER: _ClassVar[int]
    QUARANTINED_FIELD_NUMBER: _ClassVar[int]
    MISSING_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    DROPPED_FIELD_NUMBER: _ClassVar[int]
    receiver: str
    mpps: str
    patient_label: str
    study_label: str
    expected: int
    archived: int
    quarantined: _containers.RepeatedCompositeFieldContainer[_reception_pb2.IngestQuarantine]
    missing: int
    patient_id: str
    study_id: str
    dropped: int
    def __init__(self, receiver: _Optional[str] = ..., mpps: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., expected: _Optional[int] = ..., archived: _Optional[int] = ..., quarantined: _Optional[_Iterable[_Union[_reception_pb2.IngestQuarantine, _Mapping]]] = ..., missing: _Optional[int] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., dropped: _Optional[int] = ...) -> None: ...

class WatchKeepAlive(_message.Message):
    __slots__ = ("time", "cursor", "tenant_cursors", "unanswered_tenants", "full", "event_history", "tenant_event_histories")
    class TenantCursorsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    class TenantEventHistoriesEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    TIME_FIELD_NUMBER: _ClassVar[int]
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    TENANT_CURSORS_FIELD_NUMBER: _ClassVar[int]
    UNANSWERED_TENANTS_FIELD_NUMBER: _ClassVar[int]
    FULL_FIELD_NUMBER: _ClassVar[int]
    EVENT_HISTORY_FIELD_NUMBER: _ClassVar[int]
    TENANT_EVENT_HISTORIES_FIELD_NUMBER: _ClassVar[int]
    time: _timestamp_pb2.Timestamp
    cursor: str
    tenant_cursors: _containers.ScalarMap[str, str]
    unanswered_tenants: _containers.RepeatedScalarFieldContainer[str]
    full: bool
    event_history: str
    tenant_event_histories: _containers.ScalarMap[str, str]
    def __init__(self, time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., cursor: _Optional[str] = ..., tenant_cursors: _Optional[_Mapping[str, str]] = ..., unanswered_tenants: _Optional[_Iterable[str]] = ..., full: _Optional[bool] = ..., event_history: _Optional[str] = ..., tenant_event_histories: _Optional[_Mapping[str, str]] = ...) -> None: ...

class WatchRequest(_message.Message):
    __slots__ = ("scope", "cursor", "types", "tenant_cursors", "resume", "installation_feed")
    class TenantCursorsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    TYPES_FIELD_NUMBER: _ClassVar[int]
    TENANT_CURSORS_FIELD_NUMBER: _ClassVar[int]
    RESUME_FIELD_NUMBER: _ClassVar[int]
    INSTALLATION_FEED_FIELD_NUMBER: _ClassVar[int]
    scope: _scope_pb2.Scope
    cursor: str
    types: _containers.RepeatedScalarFieldContainer[EventType]
    tenant_cursors: _containers.ScalarMap[str, str]
    resume: bool
    installation_feed: bool
    def __init__(self, scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., cursor: _Optional[str] = ..., types: _Optional[_Iterable[_Union[EventType, str]]] = ..., tenant_cursors: _Optional[_Mapping[str, str]] = ..., resume: _Optional[bool] = ..., installation_feed: _Optional[bool] = ...) -> None: ...

class WatchResponse(_message.Message):
    __slots__ = ("event", "keep_alive")
    EVENT_FIELD_NUMBER: _ClassVar[int]
    KEEP_ALIVE_FIELD_NUMBER: _ClassVar[int]
    event: Event
    keep_alive: WatchKeepAlive
    def __init__(self, event: _Optional[_Union[Event, _Mapping]] = ..., keep_alive: _Optional[_Union[WatchKeepAlive, _Mapping]] = ...) -> None: ...
