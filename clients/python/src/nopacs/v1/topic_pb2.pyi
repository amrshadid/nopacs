import datetime

from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import job_pb2 as _job_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class TopicLevel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TOPIC_LEVEL_UNSPECIFIED: _ClassVar[TopicLevel]
    TOPIC_LEVEL_PATIENT: _ClassVar[TopicLevel]
    TOPIC_LEVEL_STUDY: _ClassVar[TopicLevel]
    TOPIC_LEVEL_SERIES: _ClassVar[TopicLevel]
TOPIC_LEVEL_UNSPECIFIED: TopicLevel
TOPIC_LEVEL_PATIENT: TopicLevel
TOPIC_LEVEL_STUDY: TopicLevel
TOPIC_LEVEL_SERIES: TopicLevel

class TopicTarget(_message.Message):
    __slots__ = ("patient_label", "study_label", "series_label")
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    series_label: str
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ...) -> None: ...

class TopicEntry(_message.Message):
    __slots__ = ("topic", "added", "added_by_key_id")
    TOPIC_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    ADDED_BY_KEY_ID_FIELD_NUMBER: _ClassVar[int]
    topic: str
    added: _timestamp_pb2.Timestamp
    added_by_key_id: str
    def __init__(self, topic: _Optional[str] = ..., added: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., added_by_key_id: _Optional[str] = ...) -> None: ...

class RowTopics(_message.Message):
    __slots__ = ("target", "level", "patient_id", "study_id", "series_id", "topics")
    TARGET_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ID_FIELD_NUMBER: _ClassVar[int]
    STUDY_ID_FIELD_NUMBER: _ClassVar[int]
    SERIES_ID_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    target: TopicTarget
    level: TopicLevel
    patient_id: str
    study_id: str
    series_id: str
    topics: _containers.RepeatedCompositeFieldContainer[TopicEntry]
    def __init__(self, target: _Optional[_Union[TopicTarget, _Mapping]] = ..., level: _Optional[_Union[TopicLevel, str]] = ..., patient_id: _Optional[str] = ..., study_id: _Optional[str] = ..., series_id: _Optional[str] = ..., topics: _Optional[_Iterable[_Union[TopicEntry, _Mapping]]] = ...) -> None: ...

class AddTopicsRequest(_message.Message):
    __slots__ = ("tenant", "target", "topics")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    target: TopicTarget
    topics: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, tenant: _Optional[str] = ..., target: _Optional[_Union[TopicTarget, _Mapping]] = ..., topics: _Optional[_Iterable[str]] = ...) -> None: ...

class AddTopicsResponse(_message.Message):
    __slots__ = ("row", "added")
    ROW_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    row: RowTopics
    added: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, row: _Optional[_Union[RowTopics, _Mapping]] = ..., added: _Optional[_Iterable[str]] = ...) -> None: ...

class RemoveTopicsRequest(_message.Message):
    __slots__ = ("tenant", "target", "topics")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    TOPICS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    target: TopicTarget
    topics: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, tenant: _Optional[str] = ..., target: _Optional[_Union[TopicTarget, _Mapping]] = ..., topics: _Optional[_Iterable[str]] = ...) -> None: ...

class RemoveTopicsResponse(_message.Message):
    __slots__ = ("row", "removed")
    ROW_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    row: RowTopics
    removed: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, row: _Optional[_Union[RowTopics, _Mapping]] = ..., removed: _Optional[_Iterable[str]] = ...) -> None: ...

class GetTopicsRequest(_message.Message):
    __slots__ = ("tenant", "target")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    target: TopicTarget
    def __init__(self, tenant: _Optional[str] = ..., target: _Optional[_Union[TopicTarget, _Mapping]] = ...) -> None: ...

class GetTopicsResponse(_message.Message):
    __slots__ = ("row",)
    ROW_FIELD_NUMBER: _ClassVar[int]
    row: RowTopics
    def __init__(self, row: _Optional[_Union[RowTopics, _Mapping]] = ...) -> None: ...

class ListTopicNamesRequest(_message.Message):
    __slots__ = ("tenant", "level", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    level: TopicLevel
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., level: _Optional[_Union[TopicLevel, str]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class TopicName(_message.Message):
    __slots__ = ("topic", "level", "rows")
    TOPIC_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    topic: str
    level: TopicLevel
    rows: int
    def __init__(self, topic: _Optional[str] = ..., level: _Optional[_Union[TopicLevel, str]] = ..., rows: _Optional[int] = ...) -> None: ...

class ListTopicNamesResponse(_message.Message):
    __slots__ = ("names", "next_page_token")
    NAMES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    names: _containers.RepeatedCompositeFieldContainer[TopicName]
    next_page_token: str
    def __init__(self, names: _Optional[_Iterable[_Union[TopicName, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class ChangeTopicsBySearchRequest(_message.Message):
    __slots__ = ("tenant", "level", "query", "add", "remove", "validate_only")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    QUERY_FIELD_NUMBER: _ClassVar[int]
    ADD_FIELD_NUMBER: _ClassVar[int]
    REMOVE_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    level: TopicLevel
    query: str
    add: _containers.RepeatedScalarFieldContainer[str]
    remove: _containers.RepeatedScalarFieldContainer[str]
    validate_only: bool
    def __init__(self, tenant: _Optional[str] = ..., level: _Optional[_Union[TopicLevel, str]] = ..., query: _Optional[str] = ..., add: _Optional[_Iterable[str]] = ..., remove: _Optional[_Iterable[str]] = ..., validate_only: _Optional[bool] = ...) -> None: ...

class ChangeTopicsBySearchResponse(_message.Message):
    __slots__ = ("rows", "first", "job")
    ROWS_FIELD_NUMBER: _ClassVar[int]
    FIRST_FIELD_NUMBER: _ClassVar[int]
    JOB_FIELD_NUMBER: _ClassVar[int]
    rows: int
    first: _containers.RepeatedCompositeFieldContainer[TopicTarget]
    job: _job_pb2.Job
    def __init__(self, rows: _Optional[int] = ..., first: _Optional[_Iterable[_Union[TopicTarget, _Mapping]]] = ..., job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ...) -> None: ...
