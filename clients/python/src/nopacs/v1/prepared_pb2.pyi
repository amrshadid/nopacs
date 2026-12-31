import datetime

from google.protobuf import field_mask_pb2 as _field_mask_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PreparedState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PREPARED_STATE_UNSPECIFIED: _ClassVar[PreparedState]
    PREPARED_STATE_WAITING: _ClassVar[PreparedState]
    PREPARED_STATE_FILLED: _ClassVar[PreparedState]
    PREPARED_STATE_EXPIRED: _ClassVar[PreparedState]

class PreparedCause(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PREPARED_CAUSE_UNSPECIFIED: _ClassVar[PreparedCause]
    PREPARED_CAUSE_NOTHING_ARRIVED: _ClassVar[PreparedCause]
    PREPARED_CAUSE_ARCHIVED_UNDER_OTHER_LABELS: _ClassVar[PreparedCause]

class PreparedSource(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PREPARED_SOURCE_UNSPECIFIED: _ClassVar[PreparedSource]
    PREPARED_SOURCE_API: _ClassVar[PreparedSource]
    PREPARED_SOURCE_UPLOAD: _ClassVar[PreparedSource]
    PREPARED_SOURCE_RETRIEVE: _ClassVar[PreparedSource]
PREPARED_STATE_UNSPECIFIED: PreparedState
PREPARED_STATE_WAITING: PreparedState
PREPARED_STATE_FILLED: PreparedState
PREPARED_STATE_EXPIRED: PreparedState
PREPARED_CAUSE_UNSPECIFIED: PreparedCause
PREPARED_CAUSE_NOTHING_ARRIVED: PreparedCause
PREPARED_CAUSE_ARCHIVED_UNDER_OTHER_LABELS: PreparedCause
PREPARED_SOURCE_UNSPECIFIED: PreparedSource
PREPARED_SOURCE_API: PreparedSource
PREPARED_SOURCE_UPLOAD: PreparedSource
PREPARED_SOURCE_RETRIEVE: PreparedSource

class PreparedPatient(_message.Message):
    __slots__ = ("id", "label", "state", "cause", "source", "create_time", "update_time", "expire_time", "fill_time", "etag")
    ID_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CAUSE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    FILL_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    id: str
    label: str
    state: PreparedState
    cause: PreparedCause
    source: PreparedSource
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    fill_time: _timestamp_pb2.Timestamp
    etag: str
    def __init__(self, id: _Optional[str] = ..., label: _Optional[str] = ..., state: _Optional[_Union[PreparedState, str]] = ..., cause: _Optional[_Union[PreparedCause, str]] = ..., source: _Optional[_Union[PreparedSource, str]] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., fill_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ...) -> None: ...

class PreparedStudy(_message.Message):
    __slots__ = ("id", "patient_id", "patient_label", "study_label", "state", "cause", "source", "uid_given", "create_time", "update_time", "expire_time", "fill_time", "etag")
    ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CAUSE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    UID_GIVEN_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    FILL_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    id: str
    patient_id: str
    patient_label: str
    study_label: str
    state: PreparedState
    cause: PreparedCause
    source: PreparedSource
    uid_given: bool
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    fill_time: _timestamp_pb2.Timestamp
    etag: str
    def __init__(self, id: _Optional[str] = ..., patient_id: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., state: _Optional[_Union[PreparedState, str]] = ..., cause: _Optional[_Union[PreparedCause, str]] = ..., source: _Optional[_Union[PreparedSource, str]] = ..., uid_given: _Optional[bool] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., fill_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ...) -> None: ...

class CreatePreparedPatientRequest(_message.Message):
    __slots__ = ("tenant", "label", "expire_time", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    label: str
    expire_time: _timestamp_pb2.Timestamp
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., label: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreatePreparedPatientResponse(_message.Message):
    __slots__ = ("patient",)
    PATIENT_FIELD_NUMBER: _ClassVar[int]
    patient: PreparedPatient
    def __init__(self, patient: _Optional[_Union[PreparedPatient, _Mapping]] = ...) -> None: ...

class CreatePreparedStudyRequest(_message.Message):
    __slots__ = ("tenant", "patient_label", "study_label", "study_instance_uid", "expire_time", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    patient_label: str
    study_label: str
    study_instance_uid: str
    expire_time: _timestamp_pb2.Timestamp
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., study_instance_uid: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreatePreparedStudyResponse(_message.Message):
    __slots__ = ("study", "study_instance_uid")
    STUDY_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    study: PreparedStudy
    study_instance_uid: str
    def __init__(self, study: _Optional[_Union[PreparedStudy, _Mapping]] = ..., study_instance_uid: _Optional[str] = ...) -> None: ...

class GetPreparedPatientRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetPreparedPatientResponse(_message.Message):
    __slots__ = ("patient",)
    PATIENT_FIELD_NUMBER: _ClassVar[int]
    patient: PreparedPatient
    def __init__(self, patient: _Optional[_Union[PreparedPatient, _Mapping]] = ...) -> None: ...

class GetPreparedStudyRequest(_message.Message):
    __slots__ = ("tenant", "id")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class GetPreparedStudyResponse(_message.Message):
    __slots__ = ("study",)
    STUDY_FIELD_NUMBER: _ClassVar[int]
    study: PreparedStudy
    def __init__(self, study: _Optional[_Union[PreparedStudy, _Mapping]] = ...) -> None: ...

class ListPreparedPatientsRequest(_message.Message):
    __slots__ = ("tenant", "state", "patient_label", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    state: PreparedState
    patient_label: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., state: _Optional[_Union[PreparedState, str]] = ..., patient_label: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListPreparedPatientsResponse(_message.Message):
    __slots__ = ("patients", "next_page_token")
    PATIENTS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    patients: _containers.RepeatedCompositeFieldContainer[PreparedPatient]
    next_page_token: str
    def __init__(self, patients: _Optional[_Iterable[_Union[PreparedPatient, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ListPreparedStudiesRequest(_message.Message):
    __slots__ = ("tenant", "state", "patient_label", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    state: PreparedState
    patient_label: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., state: _Optional[_Union[PreparedState, str]] = ..., patient_label: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListPreparedStudiesResponse(_message.Message):
    __slots__ = ("studies", "next_page_token")
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    studies: _containers.RepeatedCompositeFieldContainer[PreparedStudy]
    next_page_token: str
    def __init__(self, studies: _Optional[_Iterable[_Union[PreparedStudy, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UpdatePreparedPatientRequest(_message.Message):
    __slots__ = ("tenant", "id", "label", "expire_time", "update_mask", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    LABEL_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    label: str
    expire_time: _timestamp_pb2.Timestamp
    update_mask: _field_mask_pb2.FieldMask
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., label: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., etag: _Optional[str] = ...) -> None: ...

class UpdatePreparedPatientResponse(_message.Message):
    __slots__ = ("patient",)
    PATIENT_FIELD_NUMBER: _ClassVar[int]
    patient: PreparedPatient
    def __init__(self, patient: _Optional[_Union[PreparedPatient, _Mapping]] = ...) -> None: ...

class UpdatePreparedStudyRequest(_message.Message):
    __slots__ = ("tenant", "id", "study_label", "expire_time", "update_mask", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    study_label: str
    expire_time: _timestamp_pb2.Timestamp
    update_mask: _field_mask_pb2.FieldMask
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., study_label: _Optional[str] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., etag: _Optional[str] = ...) -> None: ...

class UpdatePreparedStudyResponse(_message.Message):
    __slots__ = ("study",)
    STUDY_FIELD_NUMBER: _ClassVar[int]
    study: PreparedStudy
    def __init__(self, study: _Optional[_Union[PreparedStudy, _Mapping]] = ...) -> None: ...

class RemovePreparedPatientRequest(_message.Message):
    __slots__ = ("tenant", "id", "reason")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    reason: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class RemovePreparedPatientResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class RemovePreparedStudyRequest(_message.Message):
    __slots__ = ("tenant", "id", "reason")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    id: str
    reason: str
    def __init__(self, tenant: _Optional[str] = ..., id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class RemovePreparedStudyResponse(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class PreparedRecordChanged(_message.Message):
    __slots__ = ("patient_id", "study_id", "patient_label", "study_label", "source", "uid_given", "expire_time", "cause")
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    UID_GIVEN_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    CAUSE_FIELD_NUMBER: _ClassVar[int]
    patient_id: str
    study_id: str
    patient_label: str
    study_label: str
    source: PreparedSource
    uid_given: bool
    expire_time: _timestamp_pb2.Timestamp
    cause: PreparedCause
    def __init__(self, patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., source: _Optional[_Union[PreparedSource, str]] = ..., uid_given: _Optional[bool] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., cause: _Optional[_Union[PreparedCause, str]] = ...) -> None: ...
