import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class RejectionTitle(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    REJECTION_TITLE_UNSPECIFIED: _ClassVar[RejectionTitle]
    REJECTION_TITLE_QUALITY: _ClassVar[RejectionTitle]
    REJECTION_TITLE_PATIENT_SAFETY: _ClassVar[RejectionTitle]
    REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY: _ClassVar[RejectionTitle]
    REJECTION_TITLE_RETENTION_EXPIRED: _ClassVar[RejectionTitle]
    REJECTION_TITLE_WITHDRAWN: _ClassVar[RejectionTitle]

class RejectionScope(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    REJECTION_SCOPE_UNSPECIFIED: _ClassVar[RejectionScope]
    REJECTION_SCOPE_RECEIVER: _ClassVar[RejectionScope]
    REJECTION_SCOPE_TENANT: _ClassVar[RejectionScope]

class RejectionState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    REJECTION_STATE_UNSPECIFIED: _ClassVar[RejectionState]
    REJECTION_STATE_APPLYING: _ClassVar[RejectionState]
    REJECTION_STATE_APPLIED: _ClassVar[RejectionState]
    REJECTION_STATE_UNDONE: _ClassVar[RejectionState]
    REJECTION_STATE_IGNORED: _ClassVar[RejectionState]

class RejectionOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    REJECTION_OUTCOME_UNSPECIFIED: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_PENDING: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_APPLIED: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_NOT_FOUND: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_OTHER_STUDY: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_OTHER_RECEIVER: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_HELD: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_RETENTION_MINIMUM: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_UNDONE: _ClassVar[RejectionOutcome]
    REJECTION_OUTCOME_BLOCKED: _ClassVar[RejectionOutcome]
REJECTION_TITLE_UNSPECIFIED: RejectionTitle
REJECTION_TITLE_QUALITY: RejectionTitle
REJECTION_TITLE_PATIENT_SAFETY: RejectionTitle
REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY: RejectionTitle
REJECTION_TITLE_RETENTION_EXPIRED: RejectionTitle
REJECTION_TITLE_WITHDRAWN: RejectionTitle
REJECTION_SCOPE_UNSPECIFIED: RejectionScope
REJECTION_SCOPE_RECEIVER: RejectionScope
REJECTION_SCOPE_TENANT: RejectionScope
REJECTION_STATE_UNSPECIFIED: RejectionState
REJECTION_STATE_APPLYING: RejectionState
REJECTION_STATE_APPLIED: RejectionState
REJECTION_STATE_UNDONE: RejectionState
REJECTION_STATE_IGNORED: RejectionState
REJECTION_OUTCOME_UNSPECIFIED: RejectionOutcome
REJECTION_OUTCOME_PENDING: RejectionOutcome
REJECTION_OUTCOME_APPLIED: RejectionOutcome
REJECTION_OUTCOME_NOT_FOUND: RejectionOutcome
REJECTION_OUTCOME_OTHER_STUDY: RejectionOutcome
REJECTION_OUTCOME_OTHER_RECEIVER: RejectionOutcome
REJECTION_OUTCOME_HELD: RejectionOutcome
REJECTION_OUTCOME_RETENTION_MINIMUM: RejectionOutcome
REJECTION_OUTCOME_UNDONE: RejectionOutcome
REJECTION_OUTCOME_BLOCKED: RejectionOutcome

class RejectionPolicy(_message.Message):
    __slots__ = ("callers", "titles", "scope", "before_storage")
    CALLERS_FIELD_NUMBER: _ClassVar[int]
    TITLES_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    BEFORE_STORAGE_FIELD_NUMBER: _ClassVar[int]
    callers: _containers.RepeatedScalarFieldContainer[str]
    titles: _containers.RepeatedScalarFieldContainer[RejectionTitle]
    scope: RejectionScope
    before_storage: _duration_pb2.Duration
    def __init__(self, callers: _Optional[_Iterable[str]] = ..., titles: _Optional[_Iterable[_Union[RejectionTitle, str]]] = ..., scope: _Optional[_Union[RejectionScope, str]] = ..., before_storage: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class Rejection(_message.Message):
    __slots__ = ("id", "title", "note_instance_uid", "receiver", "caller_ae_title", "caller_key_id", "caller_address", "state", "ignored_reason", "counts", "correction_ids", "received", "changed", "caller_certificate_sha256")
    ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    NOTE_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CALLER_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    CALLER_KEY_ID_FIELD_NUMBER: _ClassVar[int]
    CALLER_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    IGNORED_REASON_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    CORRECTION_IDS_FIELD_NUMBER: _ClassVar[int]
    RECEIVED_FIELD_NUMBER: _ClassVar[int]
    CHANGED_FIELD_NUMBER: _ClassVar[int]
    CALLER_CERTIFICATE_SHA256_FIELD_NUMBER: _ClassVar[int]
    id: str
    title: RejectionTitle
    note_instance_uid: str
    receiver: str
    caller_ae_title: str
    caller_key_id: str
    caller_address: str
    state: RejectionState
    ignored_reason: str
    counts: _containers.RepeatedCompositeFieldContainer[RejectionOutcomeCount]
    correction_ids: _containers.RepeatedScalarFieldContainer[str]
    received: _timestamp_pb2.Timestamp
    changed: _timestamp_pb2.Timestamp
    caller_certificate_sha256: str
    def __init__(self, id: _Optional[str] = ..., title: _Optional[_Union[RejectionTitle, str]] = ..., note_instance_uid: _Optional[str] = ..., receiver: _Optional[str] = ..., caller_ae_title: _Optional[str] = ..., caller_key_id: _Optional[str] = ..., caller_address: _Optional[str] = ..., state: _Optional[_Union[RejectionState, str]] = ..., ignored_reason: _Optional[str] = ..., counts: _Optional[_Iterable[_Union[RejectionOutcomeCount, _Mapping]]] = ..., correction_ids: _Optional[_Iterable[str]] = ..., received: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., changed: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., caller_certificate_sha256: _Optional[str] = ...) -> None: ...

class RejectionOutcomeCount(_message.Message):
    __slots__ = ("outcome", "count")
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    outcome: RejectionOutcome
    count: int
    def __init__(self, outcome: _Optional[_Union[RejectionOutcome, str]] = ..., count: _Optional[int] = ...) -> None: ...

class RejectionTarget(_message.Message):
    __slots__ = ("level", "uid", "patient_label", "study_label", "series_label", "outcome", "correction_id")
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    UID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    CORRECTION_ID_FIELD_NUMBER: _ClassVar[int]
    level: str
    uid: str
    patient_label: str
    study_label: str
    series_label: str
    outcome: RejectionOutcome
    correction_id: str
    def __init__(self, level: _Optional[str] = ..., uid: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., outcome: _Optional[_Union[RejectionOutcome, str]] = ..., correction_id: _Optional[str] = ...) -> None: ...

class ListRejectionsRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListRejectionsResponse(_message.Message):
    __slots__ = ("rejections", "next_page_token")
    REJECTIONS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    rejections: _containers.RepeatedCompositeFieldContainer[Rejection]
    next_page_token: str
    def __init__(self, rejections: _Optional[_Iterable[_Union[Rejection, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class GetRejectionRequest(_message.Message):
    __slots__ = ("tenant", "id", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class GetRejectionResponse(_message.Message):
    __slots__ = ("rejection", "targets", "next_page_token")
    REJECTION_FIELD_NUMBER: _ClassVar[int]
    TARGETS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    rejection: Rejection
    targets: _containers.RepeatedCompositeFieldContainer[RejectionTarget]
    next_page_token: str
    def __init__(self, rejection: _Optional[_Union[Rejection, _Mapping]] = ..., targets: _Optional[_Iterable[_Union[RejectionTarget, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UndoRejectionRequest(_message.Message):
    __slots__ = ("tenant", "id", "reason")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    reason: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class UndoRejectionResponse(_message.Message):
    __slots__ = ("rejection",)
    REJECTION_FIELD_NUMBER: _ClassVar[int]
    rejection: Rejection
    def __init__(self, rejection: _Optional[_Union[Rejection, _Mapping]] = ...) -> None: ...

class RejectionJob(_message.Message):
    __slots__ = ("rejection_id", "title")
    REJECTION_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    rejection_id: str
    title: RejectionTitle
    def __init__(self, rejection_id: _Optional[str] = ..., title: _Optional[_Union[RejectionTitle, str]] = ...) -> None: ...

class RejectionChanged(_message.Message):
    __slots__ = ("rejection_id", "title", "receiver", "study_label", "state", "ignored_reason", "counts")
    REJECTION_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    IGNORED_REASON_FIELD_NUMBER: _ClassVar[int]
    COUNTS_FIELD_NUMBER: _ClassVar[int]
    rejection_id: str
    title: RejectionTitle
    receiver: str
    study_label: str
    state: RejectionState
    ignored_reason: str
    counts: _containers.RepeatedCompositeFieldContainer[RejectionOutcomeCount]
    def __init__(self, rejection_id: _Optional[str] = ..., title: _Optional[_Union[RejectionTitle, str]] = ..., receiver: _Optional[str] = ..., study_label: _Optional[str] = ..., state: _Optional[_Union[RejectionState, str]] = ..., ignored_reason: _Optional[str] = ..., counts: _Optional[_Iterable[_Union[RejectionOutcomeCount, _Mapping]]] = ...) -> None: ...
